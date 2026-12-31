package middleware

import (
	"bytes"
	"net/http"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// Only buffer errors. The gateway's auth, rate-limit and task middleware
// normally emit three different error shapes, including empty HTTP 429s.
type dashScopeWriter struct {
	gin.ResponseWriter
	body bytes.Buffer
}

func (w *dashScopeWriter) Write(b []byte) (int, error) {
	if w.Status() < 400 {
		return w.ResponseWriter.Write(b)
	}
	return w.body.Write(b)
}
func (w *dashScopeWriter) WriteString(s string) (int, error) { return w.Write([]byte(s)) }

func DashScopeVideo() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.GetString(common.RequestIdKey) == "" {
			c.Set(common.RequestIdKey, common.GetUUID())
		}
		w := &dashScopeWriter{ResponseWriter: c.Writer}
		c.Writer = w
		if c.Request.Method == http.MethodPost && c.FullPath() == constant.DashScopeVideoPath && (c.ContentType() != "application/json" || !strings.EqualFold(strings.TrimSpace(c.GetHeader("X-DashScope-Async")), "enable")) {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"message": "Use application/json and X-DashScope-Async: enable."})
		} else {
			c.Next()
		}
		c.Writer = w.ResponseWriter
		status := w.Status()
		if status < 400 {
			return
		}
		raw := w.body.Bytes()
		code, msg := "InternalError", "Video request failed."
		switch status {
		case 400, 413, 422:
			code, msg = "InvalidParameter", "Invalid video parameters."
			if detail := gjson.GetBytes(raw, "message").String(); detail != "" {
				msg = detail
			}
		case 401:
			code, msg = "InvalidApiKey", "Invalid API key."
		case 402:
			code, msg = "Arrearage", "Insufficient balance."
		case 403:
			code, msg = "Model.AccessDenied", "Access denied."
		case 404:
			code, msg = "TaskNotFound", "Task does not exist."
		case 429:
			code, msg = "Throttling", "Too many requests."
		case 503:
			code, msg = "ServiceUnavailable", "Video service unavailable."
		}
		if upstream, ok := c.Get("dashscope_error"); ok {
			if e, ok := upstream.(map[string]string); ok {
				code, msg = e["code"], e["message"]
			}
		}
		c.Writer.Header().Del("Content-Length")
		c.JSON(status, gin.H{"request_id": c.GetString(common.RequestIdKey), "code": code, "message": msg})
	}
}

// SDKs send the base model. Resolve a configured resolution alias before
// token authorization, channel selection and billing, preserving the raw request.
func dashScopeRoutingModel(c *gin.Context, name, res string) string {
	if _, _, _, tiered := billing_setting.InferResolutionFromModelName(name); name == "" || tiered {
		return name
	}
	if res == "" {
		res = "1080P"
	}
	tier, ok := billing_setting.NormalizeVideoResolution(res)
	if !ok {
		return name
	}
	alias := name + "-" + strings.ToLower(tier)
	if billing_setting.GetBillingMode(alias) != billing_setting.BillingModeVideoPerSecond && billing_setting.MediaPricingFor(alias) == nil {
		return name
	}
	group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	groups := []string{group}
	if group == "auto" {
		groups = service.GetRequestAutoGroups(c, common.GetContextKeyString(c, constant.ContextKeyUserGroup))
	}
	for _, g := range groups {
		enabled := model.GetGroupEnabledModels(g)
		if slices.Contains(enabled, name) {
			return name
		}
		if slices.Contains(enabled, alias) {
			return alias
		}
	}
	return name
}
