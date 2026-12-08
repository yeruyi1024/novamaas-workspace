package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"github.com/QuantumNous/new-api/internal/testmedia"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func allowLocalhostFetchForTest(t *testing.T) {
	t.Helper()
	fs := system_setting.GetFetchSetting()
	prev := *fs
	t.Cleanup(func() {
		*fs = prev
	})
	fs.EnableSSRFProtection = false
	fs.AllowPrivateIp = true
}

type handlerRoundTripper struct {
	handlers map[string]http.Handler
}

func (rt *handlerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	h, ok := rt.handlers[req.URL.Host]
	if !ok {
		return nil, http.ErrHandlerTimeout
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	resp := rec.Result()
	resp.Request = req
	return resp, nil
}

func useMockProbeTransport(t *testing.T, handlers map[string]http.Handler) {
	t.Helper()
	allowLocalhostFetchForTest(t)
	prevHTTPClient := httpClient
	prevSSRFClient := ssrfProtectedHTTPClient
	mockClient := &http.Client{
		Transport: &handlerRoundTripper{handlers: handlers},
	}
	httpClient = mockClient
	ssrfProtectedHTTPClient = mockClient
	t.Cleanup(func() {
		httpClient = prevHTTPClient
		ssrfProtectedHTTPClient = prevSSRFClient
	})
}

func TestProbeVideoURL(t *testing.T) {
	t.Run("data URI video/mp4 base64", func(t *testing.T) {
		mp4Bytes := testmedia.MP4(1000, 3250, 0, 1280, 720, false, 128)
		dataURI := "data:video/mp4;base64," + base64.StdEncoding.EncodeToString(mp4Bytes)
		info, err := ProbeVideoURL(context.Background(), dataURI, VideoProbeOptions{})
		require.NoError(t, err)
		assert.InDelta(t, 3.25, info.DurationSeconds, 1e-6)
		assert.Equal(t, uint32(1280), info.Width)
		assert.Equal(t, uint32(720), info.Height)
	})

	t.Run("HTTP range probes large tail-moov MP4 without full download", func(t *testing.T) {
		mp4Bytes := testmedia.MP4(1000, 8750, 0, 1920, 1080, true, 512*1024)
		var reqCount atomic.Int32

		useMockProbeTransport(t, map[string]http.Handler{
			"media.example.test": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reqCount.Add(1)
				http.ServeContent(w, r, "clip.mp4", time.Unix(0, 0), bytes.NewReader(mp4Bytes))
			}),
		})

		info, err := ProbeVideoURL(context.Background(), "https://media.example.test/clip.mp4", VideoProbeOptions{})
		require.NoError(t, err)
		assert.InDelta(t, 8.75, info.DurationSeconds, 1e-6)
		assert.Equal(t, uint32(1920), info.Width)
		assert.Equal(t, uint32(1080), info.Height)
		assert.LessOrEqual(t, reqCount.Load(), int32(4))
	})

	t.Run("HTTP 200-only fallback works when Range is ignored", func(t *testing.T) {
		mp4Bytes := testmedia.MP4(1000, 4100, 0, 832, 480, false, 2048)

		useMockProbeTransport(t, map[string]http.Handler{
			"norange.example.test": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "video/mp4")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(mp4Bytes)
			}),
		})

		info, err := ProbeVideoURL(context.Background(), "https://norange.example.test/clip.mp4", VideoProbeOptions{})
		require.NoError(t, err)
		assert.InDelta(t, 4.1, info.DurationSeconds, 1e-6)
		assert.Equal(t, uint32(832), info.Width)
		assert.Equal(t, uint32(480), info.Height)
	})

	t.Run("cross-origin redirect strips Authorization header", func(t *testing.T) {
		mp4Bytes := testmedia.MP4(1000, 5000, 0, 1280, 720, true, 256*1024)
		var targetSawAuth atomic.Bool
		var originSawAuth atomic.Bool

		useMockProbeTransport(t, map[string]http.Handler{
			"portal.example.test": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") == "Bearer secret-channel-key" {
					originSawAuth.Store(true)
				}
				http.Redirect(w, r, "https://cdn.other.test/out.mp4", http.StatusFound)
			}),
			"cdn.other.test": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "" {
					targetSawAuth.Store(true)
				}
				http.ServeContent(w, r, "out.mp4", time.Unix(0, 0), bytes.NewReader(mp4Bytes))
			}),
		})

		info, err := ProbeVideoURL(context.Background(), "https://portal.example.test/download", VideoProbeOptions{
			AuthHeader: "Bearer secret-channel-key",
		})
		require.NoError(t, err)
		assert.InDelta(t, 5.0, info.DurationSeconds, 1e-6)
		assert.True(t, originSawAuth.Load())
		assert.False(t, targetSawAuth.Load(), "cross-origin redirect must never forward channel Authorization header")
	})

	t.Run("SSRF protection blocks loopback URL when enabled", func(t *testing.T) {
		fs := system_setting.GetFetchSetting()
		prev := *fs
		t.Cleanup(func() {
			*fs = prev
		})
		fs.EnableSSRFProtection = true
		fs.AllowPrivateIp = false

		_, err := ProbeVideoURL(context.Background(), "http://127.0.0.1:8080/secret.mp4", VideoProbeOptions{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "blocked")
	})

	t.Run("rejects embedded URL credentials", func(t *testing.T) {
		_, err := ProbeVideoURL(context.Background(), "https://user:pass@example.com/a.mp4", VideoProbeOptions{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "credentials")
	})

	_ = common.VideoProbeInfo{}
}
