package storage

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

func TestDecodeMediaCandidatesAcceptsMatchingImageDataURI(t *testing.T) {
	png := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52}
	container := mediaContainer{jsonPath: "content.0.image_url.url", dataURI: "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)}
	policy := model.DefaultRelayMediaStoragePolicy()

	candidates, err := decodeMediaCandidates([]mediaContainer{container}, policy)

	require.NoError(t, err)
	require.Len(t, candidates, 1)
	assert.Equal(t, "image/png", candidates[0].contentType)
	assert.Equal(t, "png", candidates[0].extension)
	assert.Equal(t, png, candidates[0].payload)
}

func TestDecodeMediaCandidatesAcceptsCaseInsensitiveDataURIMetadata(t *testing.T) {
	png := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}
	container := mediaContainer{jsonPath: "content.0.image_url.url", dataURI: "DATA:IMAGE/PNG;BASE64," + base64.StdEncoding.EncodeToString(png)}

	candidates, err := decodeMediaCandidates([]mediaContainer{container}, model.DefaultRelayMediaStoragePolicy())

	require.NoError(t, err)
	require.Len(t, candidates, 1)
	assert.Equal(t, "image/png", candidates[0].contentType)
}

func TestDecodeMediaCandidatesRejectsDeclaredTypeMismatch(t *testing.T) {
	png := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}
	container := mediaContainer{jsonPath: "content.0.image_url.url", dataURI: "data:image/webp;base64," + base64.StdEncoding.EncodeToString(png)}

	_, err := decodeMediaCandidates([]mediaContainer{container}, model.DefaultRelayMediaStoragePolicy())

	var requestErr *RequestError
	require.ErrorAs(t, err, &requestErr)
	assert.Equal(t, http.StatusBadRequest, requestErr.StatusCode)
	assert.Contains(t, requestErr.Error(), "type mismatch")
}

func TestFindVideoTaskDataURIContainersFindsImagesAndVideos(t *testing.T) {
	request := []byte(`{"seed":9007199254740993,"content":[{"image_url":{"url":"https://example.com/reference.webp"}},{"image_url":{"url":"data:image/webp;base64,UklGRg=="}},{"video_url":{"url":"data:video/mp4;base64,AAAA"}}]}`)

	containers, err := findVideoTaskDataURIContainers(request)

	require.NoError(t, err)
	require.Len(t, containers, 2)
	assert.Equal(t, "content.1.image_url.url", containers[0].jsonPath)
	assert.Equal(t, "image_url", containers[0].mediaType)
	assert.Equal(t, "data:image/webp;base64,UklGRg==", containers[0].dataURI)
	assert.Equal(t, "content.2.video_url.url", containers[1].jsonPath)
	assert.Equal(t, "video_url", containers[1].mediaType)
	assert.Equal(t, "data:video/mp4;base64,AAAA", containers[1].dataURI)
}

func TestDecodeMediaCandidatesAcceptsMatchingVideoDataURI(t *testing.T) {
	tests := []struct {
		name        string
		contentType string
		extension   string
		payload     []byte
	}{
		{name: "MP4", contentType: "video/mp4", extension: "mp4", payload: []byte{0x00, 0x00, 0x00, 0x0c, 'f', 't', 'y', 'p', 'm', 'p', '4', '2'}},
		{name: "WebM", contentType: "video/webm", extension: "webm", payload: []byte{0x1a, 0x45, 0xdf, 0xa3}},
		{name: "QuickTime", contentType: "video/quicktime", extension: "mov", payload: []byte{0x00, 0x00, 0x00, 0x0c, 'f', 't', 'y', 'p', 'q', 't', ' ', ' '}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			container := mediaContainer{
				jsonPath:  "content.0.video_url.url",
				mediaType: "video_url",
				dataURI:   "data:" + test.contentType + ";base64," + base64.StdEncoding.EncodeToString(test.payload),
			}

			candidates, err := decodeMediaCandidates([]mediaContainer{container}, model.DefaultRelayMediaStoragePolicy())

			require.NoError(t, err)
			require.Len(t, candidates, 1)
			assert.Equal(t, test.contentType, candidates[0].contentType)
			assert.Equal(t, test.extension, candidates[0].extension)
			assert.Equal(t, test.payload, candidates[0].payload)
		})
	}
}

func TestDecodeMediaCandidatesRejectsMediaFieldTypeMismatch(t *testing.T) {
	png := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}
	container := mediaContainer{
		jsonPath:  "content.0.video_url.url",
		mediaType: "video_url",
		dataURI:   "data:image/png;base64," + base64.StdEncoding.EncodeToString(png),
	}

	_, err := decodeMediaCandidates([]mediaContainer{container}, model.DefaultRelayMediaStoragePolicy())

	var requestErr *RequestError
	require.ErrorAs(t, err, &requestErr)
	assert.Equal(t, http.StatusBadRequest, requestErr.StatusCode)
	assert.Contains(t, requestErr.Error(), "video_url must contain video media")
}

func TestDecodeMediaCandidatesEnforcesAggregateLimitBeforeUpload(t *testing.T) {
	png := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}
	dataURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
	policy := model.DefaultRelayMediaStoragePolicy()
	policy.MaxFileBytes = int64(len(png))
	policy.MaxTotalBytes = int64(len(png))

	_, err := decodeMediaCandidates([]mediaContainer{{dataURI: dataURI}, {dataURI: dataURI}}, policy)

	var requestErr *RequestError
	require.ErrorAs(t, err, &requestErr)
	assert.Equal(t, http.StatusBadRequest, requestErr.StatusCode)
	assert.Contains(t, requestErr.Error(), "aggregate limit")
}

func TestReplaceMaterializedMediaURLPreservesLargeIntegerLiteral(t *testing.T) {
	body := []byte(`{"seed":9007199254740993,"content":[{"image_url":{"url":"data:image/webp;base64,UklGRg=="}}]}`)
	containers, err := findVideoTaskDataURIContainers(body)
	require.NoError(t, err)
	require.Len(t, containers, 1)

	replaced, err := replaceMaterializedMediaURL(body, containers[0].jsonPath, "https://example.com/image.webp")
	require.NoError(t, err)

	assert.Contains(t, string(replaced), `"seed":9007199254740993`)
	assert.Equal(t, "https://example.com/image.webp", gjson.GetBytes(replaced, "content.0.image_url.url").String())
}

type mockRelayMediaDriver struct {
	objects      map[string][]byte
	contentTypes map[string]string
	presignTTLs  []time.Duration
	putCount     int
	deleteCount  int
	failOnPut    int
	failPresign  bool
	presignURL   string
}

func newMockRelayMediaDriver() *mockRelayMediaDriver {
	return &mockRelayMediaDriver{
		objects:      make(map[string][]byte),
		contentTypes: make(map[string]string),
	}
}

func (d *mockRelayMediaDriver) PutObject(_ context.Context, objectKey, contentType string, _ int64, body io.Reader) (string, error) {
	d.putCount++
	if d.failOnPut > 0 && d.putCount == d.failOnPut {
		return "", errors.New("mock oss put failed")
	}
	payload, err := io.ReadAll(body)
	if err != nil {
		return "", err
	}
	d.objects[objectKey] = payload
	d.contentTypes[objectKey] = contentType
	return fmt.Sprintf("etag-%d", d.putCount), nil
}

func (d *mockRelayMediaDriver) GetObject(_ context.Context, objectKey string) (io.ReadCloser, error) {
	payload, ok := d.objects[objectKey]
	if !ok {
		return nil, errors.New("not found")
	}
	return io.NopCloser(bytes.NewReader(payload)), nil
}

func (d *mockRelayMediaDriver) PresignGet(_ context.Context, objectKey string, ttl time.Duration, _ ...ObjectGetOptions) (string, error) {
	d.presignTTLs = append(d.presignTTLs, ttl)
	if d.failPresign {
		return "", errors.New("mock oss presign failed")
	}
	if d.presignURL != "" {
		return d.presignURL, nil
	}
	return fmt.Sprintf("https://oss-mock.example.com/%s?x-oss-credential=LTAI-mock/20261208/cn-hangzhou/oss/aliyun_v4_request&x-oss-signature=mock-sig-%d&x-oss-expires=%d",
		strings.TrimLeft(objectKey, "/"), len(d.presignTTLs), int64(ttl/time.Second)), nil
}

func (d *mockRelayMediaDriver) DeleteObject(_ context.Context, objectKey string) error {
	d.deleteCount++
	delete(d.objects, objectKey)
	return nil
}

func setupRelayMediaMaterializeDB(t *testing.T, policyEnabled bool) (*gorm.DB, *model.StoragePolicy) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.StorageProfile{},
		&model.StorageCredential{},
		&model.StoragePolicy{},
		&model.StorageObject{},
	))
	previousDB := model.DB
	previousDBType := common.MainDatabaseType()
	model.DB = db
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		model.DB = previousDB
		common.SetMainDatabaseType(previousDBType)
	})

	profile := &model.StorageProfile{
		Name:         "test-oss",
		ProviderType: model.StorageProviderAliyunOSS,
		Status:       model.StorageProfileStatusEnabled,
		Endpoint:     "https://oss-cn-hangzhou.aliyuncs.com",
		Region:       "cn-hangzhou",
		Bucket:       "test-media-bucket",
		Config:       "{}",
	}
	require.NoError(t, db.Create(profile).Error)
	credential := &model.StorageCredential{
		StorageProfileID: profile.ID,
		AuthType:         model.StorageCredentialAuthEnvironment,
		Version:          1,
		Status:           model.StorageCredentialStatusActive,
	}
	require.NoError(t, db.Create(credential).Error)
	policy := model.DefaultRelayMediaStoragePolicy()
	policy.StorageProfileID = profile.ID
	policy.Enabled = policyEnabled
	require.NoError(t, db.Create(policy).Error)
	return db, policy
}

func TestFindBGWHCMMediaDataURIContainers(t *testing.T) {
	t.Run("extracts only data URI image entries and skips public URLs", func(t *testing.T) {
		body := []byte(`{"id":"task_1","prompt":"cat","media":[{"kind":"image","role":"first","url":"data:image/png;base64,iVBORw=="},{"kind":"image","role":"last","url":"https://example.com/last.png"}]}`)
		containers, err := findBGWHCMMediaDataURIContainers(body)
		require.NoError(t, err)
		require.Len(t, containers, 1)
		assert.Equal(t, "media.0.url", containers[0].jsonPath)
		assert.Equal(t, "media[0]", containers[0].mediaType)
		assert.Equal(t, "data:image/png;base64,iVBORw==", containers[0].dataURI)
	})

	t.Run("returns empty when media is absent", func(t *testing.T) {
		containers, err := findBGWHCMMediaDataURIContainers([]byte(`{"id":"task_1","prompt":"text only"}`))
		require.NoError(t, err)
		assert.Empty(t, containers)
	})

	t.Run("rejects non-image data URI kind and invalid media types", func(t *testing.T) {
		for _, bad := range []string{
			`{"media":"not-an-array"}`,
			`{"media":[123]}`,
			`{"media":[{"kind":"image","url":""}]}`,
			`{"media":[{"kind":"link","url":"data:text/html;base64,AAAA"}]}`,
		} {
			_, err := findBGWHCMMediaDataURIContainers([]byte(bad))
			var reqErr *RequestError
			require.ErrorAs(t, err, &reqErr)
			assert.Equal(t, http.StatusBadRequest, reqErr.StatusCode)
		}
	})
}

func TestMaterializeVideoTaskBase64BGWHCMUploadsDeduplicatesAndCleansUp(t *testing.T) {
	db, policy := setupRelayMediaMaterializeDB(t, true)
	driver := newMockRelayMediaDriver()
	t.Cleanup(SetObjectDriverFactoryForTest(func(*model.StorageProfile, *model.StorageCredential) (ObjectDriver, error) {
		return driver, nil
	}))

	png := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52}
	pngURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
	body := []byte(fmt.Sprintf(
		`{"id":"task_bgw_1","prompt":"cat","media":[{"kind":"image","role":"first","url":%q},{"kind":"image","role":"last","url":%q},{"kind":"image","role":"ref","url":"https://example.com/public.png"}]}`,
		pngURI, pngURI,
	))

	materialized, convertedCount, err := MaterializeVideoTaskBase64(
		context.Background(), body, 42, "req-bgw-1", "task_bgw_1", model.StoragePolicyRelayMediaTemp, Base64StagingSourceBGWHCM,
	)

	require.NoError(t, err)
	assert.Equal(t, 1, convertedCount, "identical first/last PNG payloads must be deduplicated")
	assert.Equal(t, 1, driver.putCount)
	require.Len(t, driver.presignTTLs, 1)
	assert.Equal(t, policySignedURLTTL(policy), driver.presignTTLs[0])

	firstURL := gjson.GetBytes(materialized, "media.0.url").String()
	lastURL := gjson.GetBytes(materialized, "media.1.url").String()
	publicURL := gjson.GetBytes(materialized, "media.2.url").String()
	assert.Equal(t, firstURL, lastURL)
	assert.True(t, strings.HasPrefix(firstURL, "https://oss-mock.example.com/temporary/relay-media/bgwhcm/"))
	assert.Equal(t, "https://example.com/public.png", publicURL)
	assert.NotContains(t, string(materialized), "data:image/")

	var obj model.StorageObject
	require.NoError(t, db.Where("task_id = ?", "task_bgw_1").First(&obj).Error)
	assert.Equal(t, model.StorageObjectStatusUploaded, obj.Status)
	assert.Equal(t, model.StorageObjectPurposeRelayMediaTemp, obj.Purpose)
	assert.Equal(t, "image/png", obj.ContentType)
	assert.Contains(t, obj.ObjectKey, "/bgwhcm/")
	assert.Equal(t, png, driver.objects[obj.ObjectKey])
	assert.GreaterOrEqual(t, obj.DeleteAfter, common.GetTimestamp()+policy.RetentionSeconds-5)

	// ScheduleTaskCleanup + cleanup pass deletes the object from mock OSS.
	ScheduleTaskCleanup("task_bgw_1", common.GetTimestamp()-1)
	runStorageCleanupPass("test-runner")
	assert.Equal(t, 1, driver.deleteCount)
	assert.Empty(t, driver.objects)
	require.NoError(t, db.First(&obj, obj.ID).Error)
	assert.Equal(t, model.StorageObjectStatusDeleted, obj.Status)
}

func TestMaterializeVideoTaskBase64BGWHCMErrorsAndCleanupOnFailure(t *testing.T) {
	pngA := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x01}
	pngB := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x02}
	uriA := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngA)
	uriB := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngB)

	t.Run("public URLs do not require policy or trigger upload", func(t *testing.T) {
		_, _ = setupRelayMediaMaterializeDB(t, false)
		body := []byte(`{"id":"task_pub","media":[{"kind":"image","role":"first","url":"https://example.com/a.png"}]}`)
		materialized, count, err := MaterializeVideoTaskBase64(context.Background(), body, 7, "req", "task_pub", model.StoragePolicyRelayMediaTemp, Base64StagingSourceBGWHCM)
		require.NoError(t, err)
		assert.Zero(t, count)
		assert.Equal(t, body, materialized)
	})

	t.Run("disabled policy returns 503", func(t *testing.T) {
		_, _ = setupRelayMediaMaterializeDB(t, false)
		body := []byte(fmt.Sprintf(`{"id":"task_off","media":[{"kind":"image","role":"first","url":%q}]}`, uriA))
		_, _, err := MaterializeVideoTaskBase64(context.Background(), body, 7, "req", "task_off", model.StoragePolicyRelayMediaTemp, Base64StagingSourceBGWHCM)
		var reqErr *RequestError
		require.ErrorAs(t, err, &reqErr)
		assert.Equal(t, http.StatusServiceUnavailable, reqErr.StatusCode)
	})

	t.Run("mid-upload failure marks prior uploaded object for deletion and returns 502", func(t *testing.T) {
		db, _ := setupRelayMediaMaterializeDB(t, true)
		driver := newMockRelayMediaDriver()
		driver.failOnPut = 2
		t.Cleanup(SetObjectDriverFactoryForTest(func(*model.StorageProfile, *model.StorageCredential) (ObjectDriver, error) {
			return driver, nil
		}))

		body := []byte(fmt.Sprintf(`{"id":"task_fail_put","media":[{"kind":"image","role":"first","url":%q},{"kind":"image","role":"last","url":%q}]}`, uriA, uriB))
		_, _, err := MaterializeVideoTaskBase64(context.Background(), body, 7, "req", "task_fail_put", model.StoragePolicyRelayMediaTemp, Base64StagingSourceBGWHCM)
		var reqErr *RequestError
		require.ErrorAs(t, err, &reqErr)
		assert.Equal(t, http.StatusBadGateway, reqErr.StatusCode)

		var objects []model.StorageObject
		require.NoError(t, db.Where("task_id = ?", "task_fail_put").Find(&objects).Error)
		require.Len(t, objects, 2)
		for _, obj := range objects {
			assert.Equal(t, model.StorageObjectStatusDeletePending, obj.Status)
		}
	})

	t.Run("presign failure marks object for deletion and returns 502", func(t *testing.T) {
		db, _ := setupRelayMediaMaterializeDB(t, true)
		driver := newMockRelayMediaDriver()
		driver.failPresign = true
		t.Cleanup(SetObjectDriverFactoryForTest(func(*model.StorageProfile, *model.StorageCredential) (ObjectDriver, error) {
			return driver, nil
		}))

		body := []byte(fmt.Sprintf(`{"id":"task_fail_sign","media":[{"kind":"image","role":"first","url":%q}]}`, uriA))
		_, _, err := MaterializeVideoTaskBase64(context.Background(), body, 7, "req", "task_fail_sign", model.StoragePolicyRelayMediaTemp, Base64StagingSourceBGWHCM)
		var reqErr *RequestError
		require.ErrorAs(t, err, &reqErr)
		assert.Equal(t, http.StatusBadGateway, reqErr.StatusCode)

		var obj model.StorageObject
		require.NoError(t, db.Where("task_id = ?", "task_fail_sign").First(&obj).Error)
		assert.Equal(t, model.StorageObjectStatusDeletePending, obj.Status)
	})
}

func TestMaterializeAliWanMediaUsesTemporaryOSSOnlyForURLOnlyInputs(t *testing.T) {
	_, policy := setupRelayMediaMaterializeDB(t, true)
	driver := newMockRelayMediaDriver()
	t.Cleanup(SetObjectDriverFactoryForTest(func(*model.StorageProfile, *model.StorageCredential) (ObjectDriver, error) {
		return driver, nil
	}))

	video := []byte{0, 0, 0, 20, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 0, 0, 0, 0, 'm', 'p', '4', '2'}
	videoURI := "data:video/mp4;base64," + base64.StdEncoding.EncodeToString(video)
	audioURI := "data:audio/wav;base64," + base64.StdEncoding.EncodeToString([]byte("RIFF\x24\x00\x00\x00WAVEfmt "))
	imageURI := "data:image/png;base64,iVBORw0KGgo="
	media := fmt.Sprintf(`"input":{"media":[{"type":"reference_image","url":%q},{"type":"reference_video","url":%q},{"type":"reference_audio","url":%q},{"type":"reference_video","url":"https://example.com/public.mp4"}]}`, imageURI, videoURI, audioURI)
	for _, test := range []struct {
		model         string
		wantStaged    int
		wantAudioLive bool
	}{
		{model: "wan3.0-video", wantStaged: 2},
		{model: "happywan", wantStaged: 1, wantAudioLive: true},
	} {
		t.Run(test.model, func(t *testing.T) {
			body := []byte(fmt.Sprintf(`{"model":%q,%s}`, test.model, media))
			got, count, err := MaterializeVideoTaskBase64(context.Background(), body, 42, "req", "task_"+test.model, "", Base64StagingSourceAli)
			require.NoError(t, err)
			assert.Equal(t, test.wantStaged, count)
			assert.Equal(t, imageURI, gjson.GetBytes(got, "input.media.0.url").String())
			assert.Contains(t, gjson.GetBytes(got, "input.media.1.url").String(), "/alibaba/")
			audioURL := gjson.GetBytes(got, "input.media.2.url").String()
			if test.wantAudioLive {
				assert.Equal(t, audioURI, audioURL)
			} else {
				assert.Contains(t, audioURL, "/alibaba/")
			}
			assert.Equal(t, "https://example.com/public.mp4", gjson.GetBytes(got, "input.media.3.url").String())
		})
	}
	assert.Equal(t, 3, driver.putCount)
	for _, ttl := range driver.presignTTLs {
		assert.Equal(t, policySignedURLTTL(policy), ttl)
	}
}

func TestMaterializeAliWanMediaSupportsMP3AliasOSSPassThroughAndRejectsInvalidSignedURL(t *testing.T) {
	video := []byte{0, 0, 0, 20, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 0, 0, 0, 0, 'm', 'p', '4', '2'}
	videoURI := "data:video/mp4;base64," + base64.StdEncoding.EncodeToString(video)
	rawMP3 := []byte{0xFF, 0xFB, 0x90, 0x00, 0x01, 0x02, 0x03, 0x04}
	mp3AliasURI := "data:audio/mp3;base64," + base64.StdEncoding.EncodeToString(rawMP3)
	pngURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a})

	t.Run("wan3 stages raw MP3 audio/mp3 alias and video while preserving oss://, https://, and image base64", func(t *testing.T) {
		setupRelayMediaMaterializeDB(t, true)
		driver := newMockRelayMediaDriver()
		t.Cleanup(SetObjectDriverFactoryForTest(func(*model.StorageProfile, *model.StorageCredential) (ObjectDriver, error) {
			return driver, nil
		}))

		body := []byte(fmt.Sprintf(`{
			"model": "Wan3.0-Video",
			"input": {"media": [
				{"type": "first_frame", "url": %q},
				{"type": "reference_video", "url": "https://example.com/public.mp4"},
				{"type": "reference_video", "url": "oss://dashscope-instant/abc/ref.mp4"},
				{"type": "Reference_Video", "url": %q},
				{"type": "reference_audio", "url": %q}
			]}
		}`, pngURI, videoURI, mp3AliasURI))

		got, count, err := MaterializeVideoTaskBase64(context.Background(), body, 42, "req-wan3", "task_wan3_mix", "", Base64StagingSourceAli)
		require.NoError(t, err)
		assert.Equal(t, 2, count)
		assert.Equal(t, 2, driver.putCount)
		assert.Equal(t, pngURI, gjson.GetBytes(got, "input.media.0.url").String())
		assert.Equal(t, "https://example.com/public.mp4", gjson.GetBytes(got, "input.media.1.url").String())
		assert.Equal(t, "oss://dashscope-instant/abc/ref.mp4", gjson.GetBytes(got, "input.media.2.url").String())
		assert.NoError(t, ValidateSignedHTTPSURL(gjson.GetBytes(got, "input.media.3.url").String()))
		assert.NoError(t, ValidateSignedHTTPSURL(gjson.GetBytes(got, "input.media.4.url").String()))
	})

	t.Run("happywan passes through audio/mp3 and image base64 while staging video aliases", func(t *testing.T) {
		setupRelayMediaMaterializeDB(t, true)
		driver := newMockRelayMediaDriver()
		t.Cleanup(SetObjectDriverFactoryForTest(func(*model.StorageProfile, *model.StorageCredential) (ObjectDriver, error) {
			return driver, nil
		}))

		body := []byte(fmt.Sprintf(`{
			"model": "HappyWan",
			"input": {"media": [
				{"type": "reference_image", "url": %q},
				{"type": "reference_audio", "url": %q},
				{"type": "driving_video", "url": %q}
			]}
		}`, pngURI, mp3AliasURI, videoURI))

		got, count, err := MaterializeVideoTaskBase64(context.Background(), body, 42, "req-hw", "task_hw_mix", "", Base64StagingSourceAli)
		require.NoError(t, err)
		assert.Equal(t, 1, count)
		assert.Equal(t, 1, driver.putCount)
		assert.Equal(t, pngURI, gjson.GetBytes(got, "input.media.0.url").String())
		assert.Equal(t, mp3AliasURI, gjson.GetBytes(got, "input.media.1.url").String())
		assert.NoError(t, ValidateSignedHTTPSURL(gjson.GetBytes(got, "input.media.2.url").String()))
	})

	t.Run("file and link base64 return 400", func(t *testing.T) {
		setupRelayMediaMaterializeDB(t, true)
		body := []byte(`{"model":"wan3.0-video","input":{"media":[{"type":"file","url":"data:application/pdf;base64,JVBERi0="}]}}`)
		_, _, err := MaterializeVideoTaskBase64(context.Background(), body, 42, "req-file", "task_file", "", Base64StagingSourceAli)
		var reqErr *RequestError
		require.ErrorAs(t, err, &reqErr)
		assert.Equal(t, http.StatusBadRequest, reqErr.StatusCode)
	})

	t.Run("non-HTTPS or unsigned presigned URL is rejected and object marked delete_pending", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			url  string
		}{
			{name: "http scheme", url: "http://oss-mock.example.com/obj.mp4?x-oss-signature=sig"},
			{name: "oss scheme", url: "oss://private-bucket/obj.mp4"},
			{name: "unsigned https", url: "https://oss-mock.example.com/obj.mp4?x-oss-expires=3600"},
			{name: "empty signature", url: "https://oss-mock.example.com/obj.mp4?x-oss-signature="},
		} {
			t.Run(tc.name, func(t *testing.T) {
				db, _ := setupRelayMediaMaterializeDB(t, true)
				driver := newMockRelayMediaDriver()
				driver.presignURL = tc.url
				t.Cleanup(SetObjectDriverFactoryForTest(func(*model.StorageProfile, *model.StorageCredential) (ObjectDriver, error) {
					return driver, nil
				}))

				taskID := "task_bad_sig_" + strings.ReplaceAll(tc.name, " ", "_")
				body := []byte(fmt.Sprintf(`{"model":"happywan","input":{"media":[{"type":"reference_video","url":%q}]}}`, videoURI))
				_, _, err := MaterializeVideoTaskBase64(context.Background(), body, 42, "req-bad-sig", taskID, "", Base64StagingSourceAli)
				var reqErr *RequestError
				require.ErrorAs(t, err, &reqErr)
				assert.Equal(t, http.StatusBadGateway, reqErr.StatusCode)

				var obj model.StorageObject
				require.NoError(t, db.Where("task_id = ?", taskID).First(&obj).Error)
				assert.Equal(t, model.StorageObjectStatusDeletePending, obj.Status)
			})
		}
	})
}
