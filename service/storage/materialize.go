package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

type RequestError struct {
	StatusCode int
	Err        error
}

const (
	Base64StagingSourceVolcNative  = "volc-native"
	Base64StagingSourceDoubaoVideo = "doubao-video"
	Base64StagingSourceBGWHCM      = "bgwhcm"
	Base64StagingSourceAli         = "alibaba"
)

func (err *RequestError) Error() string {
	if err == nil || err.Err == nil {
		return "storage request failed"
	}
	return err.Err.Error()
}

func (err *RequestError) Unwrap() error {
	if err == nil {
		return nil
	}
	return err.Err
}

func (err *RequestError) HTTPStatusCode() int {
	if err == nil || err.StatusCode == 0 {
		return http.StatusInternalServerError
	}
	return err.StatusCode
}

type mediaCandidate struct {
	jsonPath    string
	contentType string
	payload     []byte
	extension   string
	hash        string
}

type mediaContainer struct {
	jsonPath  string
	mediaType string
	dataURI   string
}

func MaterializeVideoTaskBase64(ctx context.Context, body []byte, userID int, requestID string, taskID string, policyKey string, source string) ([]byte, int, error) {
	if !gjson.ValidBytes(body) {
		return nil, 0, &RequestError{StatusCode: http.StatusBadRequest, Err: errors.New("request body must be valid JSON")}
	}
	var candidateContainers []mediaContainer
	var err error
	switch source {
	case Base64StagingSourceVolcNative, Base64StagingSourceDoubaoVideo:
		candidateContainers, err = findVideoTaskDataURIContainers(body)
	case Base64StagingSourceBGWHCM:
		candidateContainers, err = findBGWHCMMediaDataURIContainers(body)
	case Base64StagingSourceAli:
		candidateContainers, err = findAliMediaDataURIContainers(body)
	default:
		return nil, 0, &RequestError{StatusCode: http.StatusInternalServerError, Err: errors.New("unsupported base64 staging source")}
	}
	if err != nil {
		return nil, 0, err
	}
	if len(candidateContainers) == 0 {
		return body, 0, nil
	}
	if userID <= 0 || strings.TrimSpace(taskID) == "" {
		return nil, 0, &RequestError{StatusCode: http.StatusInternalServerError, Err: errors.New("base64 staging requires an authenticated user and task ID")}
	}
	if policyKey == "" {
		policyKey = model.StoragePolicyRelayMediaTemp
	}
	policy, profile, credential, err := ResolveEnabledPolicy(policyKey)
	if err != nil {
		return nil, 0, &RequestError{StatusCode: http.StatusServiceUnavailable, Err: fmt.Errorf("base64 staging storage is unavailable: %w", err)}
	}
	candidates, err := decodeMediaCandidates(candidateContainers, policy)
	if err != nil {
		return nil, 0, err
	}
	driver, err := driverForProfile(profile, credential)
	if err != nil {
		return nil, 0, &RequestError{StatusCode: http.StatusServiceUnavailable, Err: fmt.Errorf("initialize base64 staging storage: %w", err)}
	}

	createdObjectIDs := make([]int64, 0, len(candidates))
	materialized := append([]byte(nil), body...)
	cleanupCreatedObjects := func(message string) {
		for _, objectID := range createdObjectIDs {
			_ = model.MarkStorageObjectForDeletion(objectID, common.GetTimestamp(), message)
		}
	}
	urlsByHash := make(map[string]string, len(candidates))
	for index, candidate := range candidates {
		if signedURL, ok := urlsByHash[candidate.hash]; ok {
			materialized, err = replaceMaterializedMediaURL(materialized, candidate.jsonPath, signedURL)
			if err != nil {
				cleanupCreatedObjects("request serialization failed")
				return nil, 0, &RequestError{StatusCode: http.StatusInternalServerError, Err: fmt.Errorf("replace temporary media URL: %w", err)}
			}
			continue
		}
		objectID, objectKey, err := createRelayStorageObject(profile, policy, candidate, userID, requestID, taskID, source, index)
		if err != nil {
			cleanupCreatedObjects("request materialization failed")
			return nil, 0, &RequestError{StatusCode: http.StatusInternalServerError, Err: fmt.Errorf("record temporary media object: %w", err)}
		}
		createdObjectIDs = append(createdObjectIDs, objectID)
		etag, err := driver.PutObject(ctx, objectKey, candidate.contentType, int64(len(candidate.payload)), bytes.NewReader(candidate.payload))
		if err != nil {
			_ = model.MarkStorageObjectForDeletion(objectID, common.GetTimestamp(), "upload failed")
			cleanupCreatedObjects("request materialization failed")
			return nil, 0, &RequestError{StatusCode: http.StatusBadGateway, Err: fmt.Errorf("upload temporary media: %w", err)}
		}
		if err = model.MarkStorageObjectUploaded(objectID, etag, candidate.hash); err != nil {
			_ = model.MarkStorageObjectForDeletion(objectID, common.GetTimestamp(), "persist upload state failed")
			cleanupCreatedObjects("request materialization failed")
			return nil, 0, &RequestError{StatusCode: http.StatusInternalServerError, Err: fmt.Errorf("persist temporary media upload: %w", err)}
		}
		signedURL, err := driver.PresignGet(ctx, objectKey, policySignedURLTTL(policy))
		if err != nil {
			_ = model.MarkStorageObjectForDeletion(objectID, common.GetTimestamp(), "URL signing failed")
			cleanupCreatedObjects("request materialization failed")
			return nil, 0, &RequestError{StatusCode: http.StatusBadGateway, Err: fmt.Errorf("sign temporary media URL: %w", err)}
		}
		if source == Base64StagingSourceAli {
			if err = ValidateSignedHTTPSURL(signedURL); err != nil {
				_ = model.MarkStorageObjectForDeletion(objectID, common.GetTimestamp(), "invalid signed URL")
				cleanupCreatedObjects("request materialization failed")
				return nil, 0, &RequestError{StatusCode: http.StatusBadGateway, Err: fmt.Errorf("sign temporary media URL: %w", err)}
			}
		}
		urlsByHash[candidate.hash] = signedURL
		materialized, err = replaceMaterializedMediaURL(materialized, candidate.jsonPath, signedURL)
		if err != nil {
			cleanupCreatedObjects("request serialization failed")
			return nil, 0, &RequestError{StatusCode: http.StatusInternalServerError, Err: fmt.Errorf("replace temporary media URL: %w", err)}
		}
	}
	return materialized, len(urlsByHash), nil
}

func replaceMaterializedMediaURL(body []byte, path string, signedURL string) ([]byte, error) {
	return sjson.SetBytes(body, path, signedURL)
}

func findVideoTaskDataURIContainers(body []byte) ([]mediaContainer, error) {
	content := gjson.GetBytes(body, "content")
	if !content.IsArray() {
		return nil, &RequestError{StatusCode: http.StatusBadRequest, Err: errors.New("content must be an array")}
	}
	containers := make([]mediaContainer, 0)
	for itemIndex, item := range content.Array() {
		if !item.IsObject() {
			continue
		}
		for _, mediaType := range []string{"image_url", "video_url"} {
			media := item.Get(mediaType)
			if !media.Exists() {
				continue
			}
			if !media.IsObject() {
				return nil, &RequestError{StatusCode: http.StatusBadRequest, Err: fmt.Errorf("content[%d].%s must be an object", itemIndex, mediaType)}
			}
			url := media.Get("url")
			if url.Type != gjson.String || strings.TrimSpace(url.String()) == "" {
				return nil, &RequestError{StatusCode: http.StatusBadRequest, Err: fmt.Errorf("content[%d].%s.url must be a non-empty string", itemIndex, mediaType)}
			}
			rawURL := strings.TrimSpace(url.String())
			if strings.HasPrefix(strings.ToLower(rawURL), "data:") {
				containers = append(containers, mediaContainer{
					jsonPath:  fmt.Sprintf("content.%d.%s.url", itemIndex, mediaType),
					mediaType: mediaType,
					dataURI:   rawURL,
				})
			}
		}
	}
	return containers, nil
}

func findBGWHCMMediaDataURIContainers(body []byte) ([]mediaContainer, error) {
	media := gjson.GetBytes(body, "media")
	if !media.Exists() || media.Type == gjson.Null {
		return nil, nil
	}
	if !media.IsArray() {
		return nil, &RequestError{StatusCode: http.StatusBadRequest, Err: errors.New("media must be an array")}
	}
	containers := make([]mediaContainer, 0)
	for itemIndex, item := range media.Array() {
		if !item.IsObject() {
			return nil, &RequestError{StatusCode: http.StatusBadRequest, Err: fmt.Errorf("media[%d] must be an object", itemIndex)}
		}
		urlValue := item.Get("url")
		if urlValue.Type != gjson.String || strings.TrimSpace(urlValue.String()) == "" {
			return nil, &RequestError{StatusCode: http.StatusBadRequest, Err: fmt.Errorf("media[%d].url must be a non-empty string", itemIndex)}
		}
		rawURL := strings.TrimSpace(urlValue.String())
		if !strings.HasPrefix(strings.ToLower(rawURL), "data:") {
			continue
		}
		kind := strings.ToLower(strings.TrimSpace(item.Get("kind").String()))
		var mediaType string
		switch kind {
		case "image":
			mediaType = fmt.Sprintf("media[%d]", itemIndex)
		case "audio":
			mediaType = "audio_url"
		case "video":
			mediaType = "video_url"
		default:
			return nil, &RequestError{StatusCode: http.StatusBadRequest, Err: fmt.Errorf("media[%d] with kind %q does not support base64 staging", itemIndex, kind)}
		}
		containers = append(containers, mediaContainer{
			jsonPath:  fmt.Sprintf("media.%d.url", itemIndex),
			mediaType: mediaType,
			dataURI:   rawURL,
		})
	}
	return containers, nil
}

func decodeMediaCandidates(containers []mediaContainer, policy *model.StoragePolicy) ([]mediaCandidate, error) {
	if len(containers) > policy.MaxFiles {
		return nil, &RequestError{StatusCode: http.StatusBadRequest, Err: fmt.Errorf("base64 media count exceeds the limit of %d", policy.MaxFiles)}
	}
	allowedTypes := make(map[string]struct{})
	for _, value := range strings.Split(policy.AllowedMIMETypes, ",") {
		allowedTypes[strings.ToLower(strings.TrimSpace(value))] = struct{}{}
	}
	candidates := make([]mediaCandidate, 0, len(containers))
	var totalBytes int64
	for _, container := range containers {
		metadata, encoded, ok := strings.Cut(container.dataURI, ",")
		metadata = strings.ToLower(metadata)
		if !ok || !strings.HasSuffix(metadata, ";base64") {
			return nil, &RequestError{StatusCode: http.StatusBadRequest, Err: errors.New("media data URI must use base64 encoding")}
		}
		contentType := strings.TrimSpace(strings.TrimSuffix(metadata[5:], ";base64"))
		if contentType == "audio/mp3" {
			if _, ok := allowedTypes["audio/mpeg"]; ok {
				contentType = "audio/mpeg"
			}
		} else if contentType == "audio/wave" {
			if _, ok := allowedTypes["audio/wav"]; ok {
				contentType = "audio/wav"
			}
		}
		expectedPrefix := "image/"
		switch container.mediaType {
		case "video_url":
			expectedPrefix = "video/"
		case "audio_url":
			expectedPrefix = "audio/"
		}
		if !strings.HasPrefix(contentType, expectedPrefix) {
			return nil, &RequestError{StatusCode: http.StatusBadRequest, Err: fmt.Errorf("%s must contain %s media", container.mediaType, strings.TrimSuffix(expectedPrefix, "/"))}
		}
		if _, allowed := allowedTypes[contentType]; !allowed {
			return nil, &RequestError{StatusCode: http.StatusBadRequest, Err: fmt.Errorf("unsupported base64 media type: %s", contentType)}
		}
		if int64(len(encoded)) > policy.MaxFileBytes*4/3+8 {
			return nil, &RequestError{StatusCode: http.StatusBadRequest, Err: fmt.Errorf("base64 media exceeds the per-file limit of %d bytes", policy.MaxFileBytes)}
		}
		payload, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return nil, &RequestError{StatusCode: http.StatusBadRequest, Err: errors.New("media data URI contains invalid base64")}
		}
		if int64(len(payload)) > policy.MaxFileBytes {
			return nil, &RequestError{StatusCode: http.StatusBadRequest, Err: fmt.Errorf("base64 media exceeds the per-file limit of %d bytes", policy.MaxFileBytes)}
		}
		actualType := detectMediaContentType(payload)
		if actualType == "audio/wave" && (contentType == "audio/wav" || contentType == "audio/x-wav") {
			actualType = contentType
		}
		if actualType != contentType {
			return nil, &RequestError{StatusCode: http.StatusBadRequest, Err: fmt.Errorf("base64 media type mismatch: declared %s, detected %s", contentType, actualType)}
		}
		extension, ok := mediaExtension(contentType)
		if !ok {
			return nil, &RequestError{StatusCode: http.StatusBadRequest, Err: fmt.Errorf("unsupported base64 media type: %s", contentType)}
		}
		totalBytes += int64(len(payload))
		if totalBytes > policy.MaxTotalBytes {
			return nil, &RequestError{StatusCode: http.StatusBadRequest, Err: fmt.Errorf("base64 media exceeds the aggregate limit of %d bytes", policy.MaxTotalBytes)}
		}
		digest := sha256.Sum256(payload)
		candidates = append(candidates, mediaCandidate{
			jsonPath:    container.jsonPath,
			contentType: contentType,
			payload:     payload,
			extension:   extension,
			hash:        hex.EncodeToString(digest[:]),
		})
	}
	return candidates, nil
}

func createRelayStorageObject(profile *model.StorageProfile, policy *model.StoragePolicy, candidate mediaCandidate, userID int, requestID string, taskID string, source string, index int) (int64, string, error) {
	suffix, err := randomObjectSuffix()
	if err != nil {
		return 0, "", err
	}
	userHash := common.GenerateHMAC("storage-user:" + strconv.Itoa(userID))
	if len(userHash) > 24 {
		userHash = userHash[:24]
	}
	objectID := "obj_" + suffix
	objectKey := fmt.Sprintf("%s/%s/%s/user-%s/%s/%02d-%s.%s",
		strings.Trim(policy.ObjectPrefix, "/"),
		source,
		time.Now().UTC().Format("2006/01/02"),
		userHash,
		taskID,
		index+1,
		suffix,
		candidate.extension,
	)
	if len(objectKey) > 1024 {
		return 0, "", errors.New("temporary storage object key is too long")
	}
	object := &model.StorageObject{
		ObjectID:         objectID,
		OwnerUserID:      userID,
		RequestID:        requestID,
		TaskID:           taskID,
		StorageProfileID: profile.ID,
		StoragePolicyID:  policy.ID,
		Purpose:          model.StorageObjectPurposeRelayMediaTemp,
		ObjectKey:        objectKey,
		ContentType:      candidate.contentType,
		Size:             int64(len(candidate.payload)),
		SHA256:           candidate.hash,
		Status:           model.StorageObjectStatusUploading,
		DeleteAfter:      common.GetTimestamp() + policy.RetentionSeconds,
	}
	if err = model.CreateStorageObject(object); err != nil {
		return 0, "", err
	}
	return object.ID, objectKey, nil
}

func detectMediaContentType(payload []byte) string {
	detected := strings.ToLower(strings.TrimSpace(strings.SplitN(http.DetectContentType(payload), ";", 2)[0]))
	if detected != "application/octet-stream" {
		return detected
	}
	if isRawMP3Payload(payload) {
		return "audio/mpeg"
	}
	if len(payload) < 12 || string(payload[4:8]) != "ftyp" {
		return detected
	}
	if string(payload[8:12]) == "qt  " {
		return "video/quicktime"
	}
	if len(payload) < 16 {
		return detected
	}
	boxSize := binary.BigEndian.Uint32(payload[:4])
	if boxSize < 16 || uint64(boxSize) > uint64(len(payload)) {
		return detected
	}
	switch string(payload[8:12]) {
	case "isom", "iso2", "iso3", "iso4", "iso5", "iso6", "mp41", "mp42", "avc1", "dash", "M4V ":
		return "video/mp4"
	default:
		return detected
	}
}

func isRawMP3Payload(payload []byte) bool {
	if len(payload) < 4 {
		return false
	}
	return payload[0] == 0xFF &&
		(payload[1]&0xE0) == 0xE0 &&
		(payload[1]&0x18) != 0x08 &&
		(payload[1]&0x06) != 0x00 &&
		(payload[2]&0xF0) != 0xF0 &&
		(payload[2]&0x0C) != 0x0C
}

// ValidateSignedHTTPSURL enforces that a staged object URL is a signed HTTPS URL
// without embedded credentials or fragments.
func ValidateSignedHTTPSURL(rawURL string) error {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return errors.New("staged media URL is empty")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("invalid staged media URL: %w", err)
	}
	if !strings.EqualFold(parsed.Scheme, "https") {
		return fmt.Errorf("staged media URL must use https scheme, got %q", parsed.Scheme)
	}
	if strings.TrimSpace(parsed.Hostname()) == "" {
		return errors.New("staged media URL must include a host")
	}
	if parsed.User != nil {
		return errors.New("staged media URL must not embed credentials")
	}
	if parsed.Fragment != "" {
		return errors.New("staged media URL must not contain a fragment")
	}
	for key, values := range parsed.Query() {
		normalized := strings.ToLower(strings.TrimSpace(key))
		if normalized == "signature" || normalized == "sig" || strings.Contains(normalized, "signature") {
			for _, value := range values {
				if strings.TrimSpace(value) != "" {
					return nil
				}
			}
		}
	}
	return errors.New("staged media URL must include a signature query parameter")
}

func mediaExtension(contentType string) (string, bool) {
	switch contentType {
	case "image/jpeg":
		return "jpg", true
	case "image/png":
		return "png", true
	case "image/webp":
		return "webp", true
	case "video/mp4":
		return "mp4", true
	case "video/webm":
		return "webm", true
	case "video/quicktime":
		return "mov", true
	case "audio/mpeg":
		return "mp3", true
	case "audio/wav", "audio/x-wav":
		return "wav", true
	default:
		return "", false
	}
}
