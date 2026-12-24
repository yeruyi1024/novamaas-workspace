package controller

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// AgentAuthorize is called only after the user confirms on the existing sign-in page.
func AgentAuthorize(c *gin.Context) {
	identity, ok := requireBrowserSession(c)
	if !ok {
		return
	}
	var request struct {
		Source      string `json:"source"`
		RedirectURI string `json:"redirect_uri"`
		State       string `json:"state"`
	}
	if c.ShouldBindJSON(&request) != nil || request.Source != "electron" {
		common.ApiErrorMsg(c, "Invalid desktop authorization request")
		return
	}
	callback, err := agentCallbackURL(request.RedirectURI, request.State)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	code, _, err := model.CreateAuthFlow(model.AuthFlowCreate{
		Purpose: model.AuthFlowPurposeAgentLogin, UserId: identity.UserID, SessionId: identity.SessionID,
		Payload: strconv.FormatInt(identity.UserAuthVersion, 10), ExpiresAt: time.Now().Add(2 * time.Minute),
	})
	if err != nil {
		writeAuthSessionError(c, err)
		return
	}
	query := callback.Query()
	query.Set("code", code)
	callback.RawQuery = query.Encode()
	common.ApiSuccess(c, gin.H{"callback": callback.String()})
}

func agentCallbackURL(raw, state string) (*url.URL, error) {
	if raw == "" && state == "" {
		return url.Parse("novapath://auth/callback")
	}
	invalid := errors.New("Invalid desktop callback")
	if len(raw) > 4096 || strings.TrimSpace(state) == "" || len(state) > 512 {
		return nil, invalid
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Hostname() != "127.0.0.1" || u.EscapedPath() != "/auth/callback" || u.Fragment != "" {
		return nil, invalid
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil || port == 0 {
		return nil, invalid
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || q.Has("code") || q.Has("state") {
		return nil, invalid
	}
	q.Set("state", state)
	u.RawQuery = q.Encode()
	return u, nil
}

func agentAuthError(c *gin.Context, err error) {
	status, _ := service.AuthSessionErrorCode(err)
	switch {
	case errors.Is(err, model.ErrAuthFlowInvalid), errors.Is(err, model.ErrAuthFlowConsumed), errors.Is(err, model.ErrAuthFlowExpired), errors.Is(err, service.ErrLoginSessionInvalid), errors.Is(err, model.ErrUserSessionInactive), errors.Is(err, gorm.ErrRecordNotFound):
		status = http.StatusUnauthorized
	}
	if status >= 500 {
		common.SysError("Agent authentication failed: " + err.Error())
	}
	c.JSON(status, gin.H{"code": status * 100, "message": http.StatusText(status)})
}

func AgentExchange(c *gin.Context) {
	var request struct {
		AuthCode string `json:"authCode" binding:"required"`
	}
	if c.ShouldBindJSON(&request) != nil {
		c.JSON(400, gin.H{"code": 40000, "message": "Missing authCode"})
		return
	}
	flow, err := model.ConsumeAuthFlow(request.AuthCode, model.AuthFlowMatch{Purpose: model.AuthFlowPurposeAgentLogin})
	if err != nil {
		agentAuthError(c, err)
		return
	}
	identity, err := service.ValidateSessionReference(flow.UserId, flow.SessionId)
	if err != nil {
		agentAuthError(c, err)
		return
	}
	if flow.Payload != strconv.FormatInt(identity.UserAuthVersion, 10) {
		agentAuthError(c, service.ErrLoginSessionRevoked)
		return
	}
	user, err := model.GetUserById(identity.UserID, false)
	if err != nil {
		agentAuthError(c, err)
		return
	}
	if user.Status != common.UserStatusEnabled || user.AuthVersion != identity.UserAuthVersion {
		agentAuthError(c, service.ErrLoginSessionRevoked)
		return
	}
	token, err := model.GetOrCreateAgentToken(user.Id)
	if err != nil {
		agentAuthError(c, err)
		return
	}
	snapshot, err := service.BuildAgentAccountSnapshot(user, token)
	if err != nil {
		agentAuthError(c, err)
		return
	}
	bundle, err := service.CreateLoginSessionAtAuthVersion(user.Id, user.AuthVersion, service.AgentLoginMethod, c.ClientIP(), c.Request.UserAgent())
	if err != nil {
		agentAuthError(c, err)
		return
	}
	c.JSON(200, gin.H{"code": 0, "data": gin.H{
		"accessToken": bundle.AccessToken, "refreshToken": bundle.RefreshToken,
		"user":  snapshot.User,
		"quota": snapshot.Quota,
	}})
}

func AgentRefresh(c *gin.Context) {
	var request struct {
		RefreshToken string `json:"refreshToken" binding:"required"`
	}
	if c.ShouldBindJSON(&request) != nil {
		agentAuthError(c, service.ErrRefreshTokenInvalid)
		return
	}
	bundle, _, err := service.RefreshAgentSession(request.RefreshToken, c.ClientIP(), c.Request.UserAgent())
	if err != nil {
		agentAuthError(c, err)
		return
	}
	c.JSON(200, gin.H{"code": 0, "data": gin.H{"accessToken": bundle.AccessToken, "refreshToken": bundle.RefreshToken}})
}

func AgentLogout(c *gin.Context) {
	if _, err := model.RevokeUserSession(c.GetInt("id"), c.GetString("agent_session_id"), "agent_logout"); err != nil {
		agentAuthError(c, err)
		return
	}
	c.JSON(200, gin.H{"code": 0, "data": nil})
}
