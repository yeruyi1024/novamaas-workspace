package middleware

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"

	"github.com/gin-gonic/gin"
)

func KlingRequestConvert() func(c *gin.Context) {
	return func(c *gin.Context) {
		// Keep extensions and numeric literals intact in the routing envelope.
		var originalReq map[string]json.RawMessage
		if err := common.UnmarshalBodyReusable(c, &originalReq); err != nil {
			c.Next()
			return
		}

		// Support both model_name and model fields
		model := common.JsonRawMessageToString(originalReq["model"])
		if name := common.JsonRawMessageToString(originalReq["model_name"]); name != "" {
			if model != "" && model != name {
				c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"message": "model and model_name must agree"})
				return
			}
			model = name
		}
		prompt := common.JsonRawMessageToString(originalReq["prompt"])

		unifiedReq := map[string]interface{}{
			"model":    model,
			"prompt":   prompt,
			"metadata": originalReq,
		}

		jsonData, err := common.Marshal(unifiedReq)
		if err != nil {
			c.Next()
			return
		}

		// Rewrite request body and path
		c.Request.Body = io.NopCloser(bytes.NewBuffer(jsonData))
		c.Request.URL.Path = "/v1/video/generations"
		c.Set(constant.ContextKeyKlingLegacyV1Route, true)
		// The caller already selected the endpoint. Image inputs may use
		// vendor-specific fields instead of the single "image" shorthand.
		if c.FullPath() == "/kling/v1/videos/image2video" {
			c.Set("action", constant.TaskActionGenerate)
		} else {
			c.Set("action", constant.TaskActionTextGenerate)
		}

		// We have to reset the cached body storage so downstream handlers read the rewritten body
		common.CleanupBodyStorage(c)
		c.Set(common.KeyRequestBody, jsonData)
		c.Next()
	}
}
