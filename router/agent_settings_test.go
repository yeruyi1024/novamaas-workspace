package router

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAgentSettingsWeb(t *testing.T) {
	f := setupDocumentationFixture(t)
	user := f.users[common.RoleCommonUser]
	auth := f.tokens[common.RoleCommonUser]
	const path = "/api/agent/settings"
	request := func(method, url, body string, success bool) map[string]any {
		t.Helper()
		req := httptest.NewRequest(method, url, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+auth)
		w := httptest.NewRecorder()
		f.engine.ServeHTTP(w, req)
		require.Equal(t, 200, w.Code, w.Body.String())
		var response struct {
			Success bool
			Data    map[string]any
		}
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
		require.Equal(t, success, response.Success, w.Body.String())
		return response.Data
	}
	w := httptest.NewRecorder()
	f.engine.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path+"/ensure", nil))
	require.Equal(t, http.StatusUnauthorized, w.Code)
	initial := request("POST", path+"/ensure", "", true)
	assert.Equal(t, model.AgentTokenName, initial["name"])
	assert.NotContains(t, initial, "key")
	assert.NotContains(t, initial, "id")
	token, err := model.GetAgentToken(user.Id)
	require.NoError(t, err)
	other, err := model.GetOrCreateAgentToken(f.users[common.RoleAdminUser].Id)
	require.NoError(t, err)
	payload := `{"id":` + strconv.Itoa(other.Id) + `,"name":"other","status":2,"expired_time":-1,"unlimited_quota":false,"remain_quota":50,"group":"","auto_groups":[],"cross_group_retry":false,"model_limits":"test-model","allow_ips":"127.0.0.1/32"}`
	saved := request("PUT", path, payload, true)
	assert.NotContains(t, saved, "key")
	assert.Equal(t, true, saved["model_limits_enabled"])
	assert.Equal(t, float64(2), saved["status"])
	assert.Equal(t, saved, request("POST", path+"/ensure", "", true))
	after, err := model.GetOrCreateAgentToken(user.Id)
	require.NoError(t, err)
	assert.Equal(t, token.Id, after.Id)
	assert.Equal(t, model.AgentTokenName, after.Name)
	otherAfter, err := model.GetAgentToken(other.UserId)
	require.NoError(t, err)
	assert.Equal(t, common.TokenStatusEnabled, otherAfter.Status)
	require.NoError(t, model.DB.Model(token).Update("remain_quota", 32).Error)
	saved = request("PUT", path, strings.Replace(payload, `"remain_quota":50,`, "", 1), true)
	assert.Equal(t, float64(32), saved["remain_quota"])
	for _, bad := range []string{`{}`, strings.Replace(payload, ":50", ":-1", 1), strings.Replace(payload, "127.0.0.1/32", "invalid", 1), strings.Replace(payload, `"group":""`, `"group":"forbidden"`, 1)} {
		request("PUT", path, bad, false)
	}
	assert.Equal(t, saved, request("POST", path+"/ensure", "", true))

	ordinary := &model.Token{UserId: user.Id, Name: "ordinary", Key: "ordinary-test-key", UnlimitedQuota: true, ExpiredTime: -1}
	require.NoError(t, ordinary.Insert())
	for _, url := range []string{"/api/token/", "/api/token/search"} {
		data := request("GET", url, "", true)
		assert.Equal(t, float64(1), data["total"])
		require.Len(t, data["items"], 1)
		assert.Equal(t, "ordinary", data["items"].([]any)[0].(map[string]any)["name"])
	}
	assert.Equal(t, float64(0), request("GET", "/api/token/search?keyword=novapath", "", true)["total"])
	id := strconv.Itoa(token.Id)
	request("GET", "/api/token/"+id, "", false)
	request("PUT", "/api/token/?status_only=true", `{"id":`+id+`,"status":1}`, false)
	request("PUT", "/api/token/", `{"id":`+id+`,"name":"novapath","unlimited_quota":true}`, false)
	request("DELETE", "/api/token/"+id, "", false)
	request("GET", "/api/token/"+strconv.Itoa(ordinary.Id), "", true)
	assert.Equal(t, saved, request("POST", path+"/ensure", "", true))
}
