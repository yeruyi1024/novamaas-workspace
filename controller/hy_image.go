package controller

import (
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func ListHyImageOrders(c *gin.Context) {
	if !canViewFinancialAccounting(c) {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	query := model.DB.Omit("evidence")
	if id := c.Query("request_id"); id != "" {
		query = query.Where("request_id = ?", id)
	} else {
		query = query.Where("(stage NOT IN ? OR (stage = ? AND delivery <> ?))", []string{"complete", "released", "reserve_failed"}, "complete", "delivered")
	}
	var orders []model.HyImageOrder
	if err := query.Order("created_at, request_id").Limit(100).Find(&orders).Error; err != nil {
		billingError(c, err)
		return
	}
	common.ApiSuccess(c, orders)
}

func ReviewHyImageOrder(c *gin.Context) {
	if _, ok := middleware.GetSessionAuthIdentity(c); !ok || c.GetInt("role") != common.RoleRootUser {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	var order model.HyImageOrder
	if err := model.DB.Where("request_id = ?", c.Param("request_id")).First(&order).Error; err != nil {
		billingError(c, err)
		return
	}
	var err error
	switch c.Param("action") {
	case "release-confirmed-uncharged":
		err = order.Release(c.GetInt("id"))
	case "repair-accounting":
		actor := c.GetInt("id")
		if order.Stage == "settlement_failed" || order.Stage == "settling" && order.UpdatedAt <= common.GetTimestamp()-1200 {
			err = order.Settle(actor)
		}
		if err == nil {
			err = order.WriteEvidence(actor)
		}
	default:
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	if err != nil {
		billingError(c, err)
		return
	}
	common.ApiSuccess(c, order.RequestID)
}
