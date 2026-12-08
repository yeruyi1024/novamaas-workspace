package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/system_setting"
)

const (
	defaultVideoProbeTimeout    = 15 * time.Second
	videoProbeInitialRangeBytes = 64 << 10 // 64 KiB
	videoProbeRangeChunkBytes   = 128 << 10
	videoProbeMaxRangeFetches   = 16
	videoProbeMaxRangeTotalRead = 4 << 20  // 4 MiB
	defaultVideoProbeMaxBytes   = 20 << 20 // 20 MiB fallback when Range is unsupported
	maxDataURIVideoBytes        = 50 << 20 // 50 MiB
	videoProbeFastProbePrefix   = 1 << 20  // 1 MiB fast check on 200-only responses
)

// VideoProbeOptions configures remote video duration/metadata probing.
type VideoProbeOptions struct {
	Proxy            string
	AuthHeader       string
	MaxDownloadBytes int64
	Timeout          time.Duration
}

// ProbeVideoURL fetches minimal container headers (preferring HTTP Range requests)
// and extracts verified video duration and dimensions in pure Go.
func ProbeVideoURL(ctx context.Context, rawURL string, opts VideoProbeOptions) (common.VideoProbeInfo, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return common.VideoProbeInfo{}, errors.New("video url is empty")
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "data:") {
		return probeVideoDataURI(trimmed)
	}

	parsed, err := url.Parse(trimmed)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" || parsed.User != nil {
		return common.VideoProbeInfo{}, errors.New("video url must be an http(s) URL without credentials")
	}

	if err := validateVideoProbeURL(ctx, trimmed, opts.Proxy); err != nil {
		return common.VideoProbeInfo{}, fmt.Errorf("video url blocked: %w", err)
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultVideoProbeTimeout
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	client, err := newVideoProbeHTTPClient(opts.Proxy, parsed)
	if err != nil {
		return common.VideoProbeInfo{}, err
	}

	maxDownload := opts.MaxDownloadBytes
	if maxDownload <= 0 {
		maxDownload = defaultVideoProbeMaxBytes
	}

	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, trimmed, nil)
	if err != nil {
		return common.VideoProbeInfo{}, fmt.Errorf("build video probe request: %w", err)
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=0-%d", videoProbeInitialRangeBytes-1))
	if opts.AuthHeader != "" {
		req.Header.Set("Authorization", opts.AuthHeader)
	}

	resp, err := client.Do(req)
	if err != nil {
		return common.VideoProbeInfo{}, fmt.Errorf("fetch video metadata: %w", err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusPartialContent:
		totalSize, ok := parseContentRangeTotalSize(resp.Header.Get("Content-Range"))
		initialChunk, readErr := io.ReadAll(io.LimitReader(resp.Body, videoProbeRangeChunkBytes+1))
		if readErr != nil {
			return common.VideoProbeInfo{}, fmt.Errorf("read initial video range: %w", readErr)
		}
		if len(initialChunk) == 0 {
			return common.VideoProbeInfo{}, errors.New("empty video range response")
		}
		if !ok || totalSize <= int64(len(initialChunk)) {
			return common.ProbeVideo(bytes.NewReader(initialChunk))
		}
		rangeURL := trimmed
		rangeAuth := opts.AuthHeader
		if resp.Request != nil && resp.Request.URL != nil {
			rangeURL = resp.Request.URL.String()
			if !sameOriginURL(parsed, resp.Request.URL) {
				rangeAuth = ""
			}
		}
		rs := &httpRangeReadSeeker{
			ctx:        probeCtx,
			client:     client,
			targetURL:  rangeURL,
			authHeader: rangeAuth,
			totalSize:  totalSize,
			fetches:    1,
			totalRead:  int64(len(initialChunk)),
			chunks:     []rangeChunk{{start: 0, data: initialChunk}},
		}
		return common.ProbeVideo(rs)

	case http.StatusOK:
		if resp.ContentLength > maxDownload {
			// Still try probing the first prefix in case the container is faststart.
			prefix, readErr := io.ReadAll(io.LimitReader(resp.Body, videoProbeFastProbePrefix))
			if readErr != nil {
				return common.VideoProbeInfo{}, fmt.Errorf("read video prefix: %w", readErr)
			}
			info, probeErr := common.ProbeVideo(bytes.NewReader(prefix))
			if probeErr == nil {
				return info, nil
			}
			return common.VideoProbeInfo{}, fmt.Errorf("video exceeds probe download limit (%d bytes) and server does not support Range: %w", maxDownload, probeErr)
		}
		// Read first chunk to succeed immediately for faststart files without downloading the full body.
		prefix, readErr := io.ReadAll(io.LimitReader(resp.Body, videoProbeFastProbePrefix))
		if readErr != nil {
			return common.VideoProbeInfo{}, fmt.Errorf("read video stream: %w", readErr)
		}
		if info, probeErr := common.ProbeVideo(bytes.NewReader(prefix)); probeErr == nil {
			return info, nil
		}
		if int64(len(prefix)) < videoProbeFastProbePrefix {
			return common.ProbeVideo(bytes.NewReader(prefix))
		}
		remainingLimit := maxDownload - int64(len(prefix))
		rest, readErr := io.ReadAll(io.LimitReader(resp.Body, remainingLimit+1))
		if readErr != nil {
			return common.VideoProbeInfo{}, fmt.Errorf("read remaining video body: %w", readErr)
		}
		if int64(len(prefix))+int64(len(rest)) > maxDownload {
			return common.VideoProbeInfo{}, fmt.Errorf("video exceeds probe download limit (%d bytes)", maxDownload)
		}
		full := make([]byte, 0, len(prefix)+len(rest))
		full = append(full, prefix...)
		full = append(full, rest...)
		return common.ProbeVideo(bytes.NewReader(full))

	default:
		return common.VideoProbeInfo{}, fmt.Errorf("video probe upstream HTTP %d", resp.StatusCode)
	}
}

func probeVideoDataURI(raw string) (common.VideoProbeInfo, error) {
	meta, encoded, ok := strings.Cut(strings.TrimSpace(raw), ",")
	lowerMeta := strings.ToLower(strings.TrimSpace(meta))
	if !ok || !strings.HasPrefix(lowerMeta, "data:") || !strings.HasSuffix(lowerMeta, ";base64") {
		return common.VideoProbeInfo{}, errors.New("video data URI must use base64 encoding")
	}
	contentType := strings.TrimSpace(strings.TrimSuffix(lowerMeta[5:], ";base64"))
	if !strings.HasPrefix(contentType, "video/") {
		return common.VideoProbeInfo{}, fmt.Errorf("data URI must contain video media, got %q", contentType)
	}
	if int64(len(encoded)) > maxDataURIVideoBytes*4/3+8 {
		return common.VideoProbeInfo{}, errors.New("video data URI exceeds maximum size limit")
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(strings.TrimSpace(encoded))
		if err != nil {
			return common.VideoProbeInfo{}, errors.New("video data URI contains invalid base64")
		}
	}
	if int64(len(decoded)) > maxDataURIVideoBytes {
		return common.VideoProbeInfo{}, errors.New("video data URI exceeds maximum size limit")
	}
	return common.ProbeVideo(bytes.NewReader(decoded))
}

func validateVideoProbeURL(ctx context.Context, rawURL, proxy string) error {
	if strings.TrimSpace(proxy) == "" {
		return ValidateSSRFProtectedFetchURLWithContext(ctx, rawURL)
	}
	fetchSetting := system_setting.GetFetchSetting()
	return common.ValidateURLWithFetchSetting(
		rawURL,
		fetchSetting.EnableSSRFProtection,
		fetchSetting.AllowPrivateIp,
		fetchSetting.DomainFilterMode,
		fetchSetting.IpFilterMode,
		fetchSetting.DomainList,
		fetchSetting.IpList,
		fetchSetting.AllowedPorts,
		fetchSetting.ApplyIPFilterForDomain,
	)
}

func newVideoProbeHTTPClient(proxy string, initialURL *url.URL) (*http.Client, error) {
	base := GetSSRFProtectedHTTPClient()
	if base == nil {
		base = newProtectedFetchHTTPClient()
	}
	if strings.TrimSpace(proxy) != "" {
		proxyClient, err := GetHttpClientWithProxy(proxy)
		if err != nil {
			return nil, fmt.Errorf("create proxy http client: %w", err)
		}
		base = proxyClient
	}
	cloned := *base
	cloned.Timeout = 0
	cloned.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		if err := validateVideoProbeURL(req.Context(), req.URL.String(), proxy); err != nil {
			return err
		}
		if initialURL != nil && !sameOriginURL(initialURL, req.URL) {
			req.Header.Del("Authorization")
		}
		return nil
	}
	return &cloned, nil
}

func sameOriginURL(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Host, b.Host)
}

func parseContentRangeTotalSize(header string) (int64, bool) {
	// Format: "bytes 0-65535/1234567"
	header = strings.TrimSpace(header)
	if header == "" {
		return 0, false
	}
	_, totalStr, ok := strings.Cut(header, "/")
	if !ok {
		return 0, false
	}
	totalStr = strings.TrimSpace(totalStr)
	if totalStr == "" || totalStr == "*" {
		return 0, false
	}
	total, err := strconv.ParseInt(totalStr, 10, 64)
	if err != nil || total <= 0 {
		return 0, false
	}
	return total, true
}

type rangeChunk struct {
	start int64
	data  []byte
}

type httpRangeReadSeeker struct {
	ctx        context.Context
	client     *http.Client
	targetURL  string
	authHeader string
	totalSize  int64
	pos        int64
	fetches    int
	totalRead  int64
	chunks     []rangeChunk
}

func (rs *httpRangeReadSeeker) Seek(offset int64, whence int) (int64, error) {
	var target int64
	switch whence {
	case io.SeekStart:
		target = offset
	case io.SeekCurrent:
		target = rs.pos + offset
	case io.SeekEnd:
		target = rs.totalSize + offset
	default:
		return 0, errors.New("invalid seek whence")
	}
	if target < 0 {
		return 0, errors.New("negative seek position")
	}
	rs.pos = target
	return rs.pos, nil
}

func (rs *httpRangeReadSeeker) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if rs.pos >= rs.totalSize {
		return 0, io.EOF
	}
	if n, ok := rs.readFromCache(p); ok {
		rs.pos += int64(n)
		return n, nil
	}
	if err := rs.fetchAt(rs.pos, int64(len(p))); err != nil {
		return 0, err
	}
	if n, ok := rs.readFromCache(p); ok {
		rs.pos += int64(n)
		return n, nil
	}
	return 0, io.EOF
}

func (rs *httpRangeReadSeeker) readFromCache(p []byte) (int, bool) {
	for _, c := range rs.chunks {
		end := c.start + int64(len(c.data))
		if rs.pos >= c.start && rs.pos < end {
			n := copy(p, c.data[rs.pos-c.start:])
			return n, true
		}
	}
	return 0, false
}

func (rs *httpRangeReadSeeker) fetchAt(start int64, minLen int64) error {
	if rs.fetches >= videoProbeMaxRangeFetches {
		return errors.New("video probe exceeded maximum range requests")
	}
	if rs.totalRead >= videoProbeMaxRangeTotalRead {
		return errors.New("video probe exceeded maximum metadata read budget")
	}
	chunkLen := int64(videoProbeRangeChunkBytes)
	if minLen > chunkLen {
		chunkLen = minLen
	}
	remainingBudget := videoProbeMaxRangeTotalRead - rs.totalRead
	if chunkLen > remainingBudget {
		chunkLen = remainingBudget
	}
	end := start + chunkLen - 1
	if end >= rs.totalSize {
		end = rs.totalSize - 1
	}
	if end < start {
		return io.EOF
	}

	req, err := http.NewRequestWithContext(rs.ctx, http.MethodGet, rs.targetURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
	if rs.authHeader != "" {
		req.Header.Set("Authorization", rs.authHeader)
	}
	resp, err := rs.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusPartialContent {
		return fmt.Errorf("unexpected status %d on range fetch", resp.StatusCode)
	}
	expectedLen := end - start + 1
	data, err := io.ReadAll(io.LimitReader(resp.Body, expectedLen+1))
	if err != nil {
		return err
	}
	if len(data) == 0 {
		return io.EOF
	}
	if int64(len(data)) > expectedLen {
		data = data[:expectedLen]
	}
	rs.fetches++
	rs.totalRead += int64(len(data))
	rs.chunks = append(rs.chunks, rangeChunk{start: start, data: data})
	return nil
}
