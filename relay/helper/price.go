package helper

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	hosttypes "github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

func modelPriceNotConfiguredError(modelName string, userId int) error {
	if model.IsAdmin(userId) {
		return fmt.Errorf(
			"模型 %s 的价格未配置。请前往「系统设置 → 运营设置」开启自用模式，或在「系统设置 → 分组与模型定价设置」中为该模型配置价格；"+
				"Model %s price not configured. Go to System Settings → Operation Settings to enable self-use mode, or configure the model price in System Settings → Group & Model Pricing.",
			modelName, modelName,
		)
	}
	return fmt.Errorf(
		"模型 %s 的价格尚未由管理员配置，暂时无法使用，请联系站点管理员开启该模型；"+
			"Model %s has not been priced by the administrator yet. Please contact the site administrator to enable this model.",
		modelName, modelName,
	)
}

// https://docs.claude.com/en/docs/build-with-claude/prompt-caching#1-hour-cache-duration
const claudeCacheCreation1hMultiplier = 6 / 3.75

// defaultTieredPreConsumeMaxTokens is the fallback completion-token estimate
// used for tiered expression pre-consume when the client omits max_tokens, so
// the pre-consumed quota still reflects a plausible output cost in paid groups.
const defaultTieredPreConsumeMaxTokens = 8192

// ResolveSaleRatio takes the selected channel explicitly. ChannelMeta can
// still describe the previous attempt until the adaptor initializes.
func ResolveSaleRatio(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, channelID int) (hosttypes.GroupRatioInfo, error) {
	if group := common.GetContextKeyString(ctx, constant.ContextKeyAutoGroup); group != "" {
		relayInfo.UsingGroup = group
	}
	group := relayInfo.UsingGroup
	var channel model.ChannelSalePrice
	// Health probes can test a channel outside the operator's resource group.
	if channelID > 0 && !relayInfo.IsChannelTest {
		if group == "auto" || group == "" || !ratio_setting.ContainsGroupRatio(group) {
			return hosttypes.GroupRatioInfo{}, fmt.Errorf("missing resolved group")
		}
		price, configured, err := model.LookupChannelSalePrice(group, channelID)
		if err != nil {
			logger.LogError(ctx, fmt.Sprintf("cannot verify sale price group=%q channel=%d: %v", group, channelID, err))
			return hosttypes.GroupRatioInfo{}, fmt.Errorf("channel pricing unavailable")
		}
		channel = price
		if configured {
			relayInfo.ChannelPricing = true
			relayInfo.ForcePreConsume = true
		}
	}
	groupRatioInfo := hosttypes.GroupRatioInfo{GroupSpecialRatio: -1}
	groupRatioInfo.SaleSnapshotVersion = 1
	if special, ok := ratio_setting.GetGroupGroupRatio(relayInfo.UserGroup, group); ok {
		groupRatioInfo.GroupSpecialRatio = special
		groupRatioInfo.GroupRatio = special
		groupRatioInfo.HasSpecialRatio = true
		groupRatioInfo.SaleRatioSource = "customer"
	} else if channel.Ratio != nil {
		groupRatioInfo.GroupRatio = *channel.Ratio
		groupRatioInfo.SaleRatioSource = "channel"
		groupRatioInfo.SaleRuleVersion = channel.Version
	} else {
		groupRatioInfo.GroupRatio = ratio_setting.GetGroupRatio(group)
		groupRatioInfo.SaleRatioSource = "group"
	}
	groupRatioInfo.SaleBaseRatio = common.GetPointer(groupRatioInfo.GroupRatio)

	// Freeze the time window once, including an unmatched window. A retry
	// may change the underlying group but must never compound the time rate.
	if relayInfo.PricingTime.IsZero() {
		at := common.GetContextKeyTime(ctx, constant.ContextKeyRequestReceivedTime)
		if at.IsZero() {
			at = relayInfo.StartTime
		}
		if at.IsZero() {
			at = time.Now()
		}
		relayInfo.PricingTime = at
		relayInfo.TimePrice = billing_setting.MatchTimePrice(relayInfo.OriginModelName, at)
	}
	if price := relayInfo.TimePrice; price != nil {
		price.BaseGroupRatio = groupRatioInfo.GroupRatio
		// All quota, audit and cost-basis paths consume the effective ratio.
		groupRatioInfo.GroupRatio = decimal.NewFromFloat(price.BaseGroupRatio).Mul(decimal.NewFromFloat(price.Multiplier)).InexactFloat64()
	}
	if math.IsInf(groupRatioInfo.GroupRatio, 0) || math.IsNaN(groupRatioInfo.GroupRatio) || groupRatioInfo.GroupRatio < 0 {
		return hosttypes.GroupRatioInfo{}, fmt.Errorf("invalid sale ratio")
	}
	return groupRatioInfo, nil
}

// resolveModelPrice freezes the CNY quote independently of the selected
// channel. A task retry may change group, but not the request's exchange rate.
func resolveModelPrice(info *relaycommon.RelayInfo, printErr bool) (float64, bool, error) {
	if info.CNYQuote == nil {
		quote, err := ratio_setting.QuoteCNY(info.OriginModelName)
		if err != nil {
			return 0, false, err
		}
		info.CNYQuote = quote
	}
	if quote := info.CNYQuote; quote != nil {
		if quote.PerRequest != nil {
			return quote.ModelPrice(), true, nil
		}
		return -1, false, nil
	}
	price, ok := ratio_setting.GetModelPrice(info.OriginModelName, printErr)
	return price, ok, nil
}

func ModelPriceHelper(c *gin.Context, info *relaycommon.RelayInfo, promptTokens int, meta *types.TokenCountMeta) (hosttypes.PriceData, error) {

	ratio, err := ResolveSaleRatio(c, info, info.GetChannelID())
	if err != nil {
		return hosttypes.PriceData{}, err
	}
	return ModelPriceWithRatio(c, info, promptTokens, meta, ratio)
}

func ModelPriceWithRatio(c *gin.Context, info *relaycommon.RelayInfo, promptTokens int, meta *types.TokenCountMeta, groupRatioInfo hosttypes.GroupRatioInfo) (hosttypes.PriceData, error) {
	if info.OriginModelName == common.HyImageModel {
		return hyImagePrice(info, groupRatioInfo)
	}

	// Check if this model uses tiered_expr billing
	if billing_setting.GetBillingMode(info.OriginModelName) == billing_setting.BillingModeTieredExpr {
		return modelPriceHelperTiered(c, info, promptTokens, meta, groupRatioInfo)
	}

	modelPrice, usePrice, err := resolveModelPrice(info, false)
	if err != nil {
		return hosttypes.PriceData{}, err
	}
	var preConsumedQuota int
	var modelRatio float64
	var completionRatio float64
	var cacheRatio float64
	var imageRatio float64
	var cacheCreationRatio float64
	var cacheCreationRatio5m float64
	var cacheCreationRatio1h float64
	var audioRatio float64
	var audioCompletionRatio float64
	if !usePrice {
		preConsumedTokens := common.Max(promptTokens, common.PreConsumedQuota)
		if meta.MaxTokens != 0 {
			preConsumedTokens += meta.MaxTokens
		}
		var success bool
		var matchName string
		if quote := info.CNYQuote; quote != nil {
			modelRatio, success = quote.ModelRatio(), true
		} else {
			modelRatio, success, matchName = ratio_setting.GetModelRatio(info.OriginModelName)
		}
		if !success && !info.UserSetting.AcceptUnsetRatioModel {
			return hosttypes.PriceData{}, modelPriceNotConfiguredError(matchName, info.UserId)
		}
		completionRatio = ratio_setting.GetCompletionRatio(info.OriginModelName)
		cacheRatio, _ = ratio_setting.GetCacheRatio(info.OriginModelName)
		cacheCreationRatio, _ = ratio_setting.GetCreateCacheRatio(info.OriginModelName)
		cacheCreationRatio5m = cacheCreationRatio
		// 固定1h和5min缓存写入价格的比例
		cacheCreationRatio1h = cacheCreationRatio * claudeCacheCreation1hMultiplier
		imageRatio, _ = ratio_setting.GetImageRatio(info.OriginModelName)
		audioRatio = ratio_setting.GetAudioRatio(info.OriginModelName)
		audioCompletionRatio = ratio_setting.GetAudioCompletionRatio(info.OriginModelName)
		if info.CNYQuote != nil {
			units := decimal.NewFromInt(int64(preConsumedTokens))
			preConsumedQuota, err = common.QuotaFromDecimalStrict(info.CNYQuote.WholeQuota(units, groupRatioInfo.GroupRatio))
		} else {
			preConsumedQuota, err = common.QuotaFromFloatStrict(float64(preConsumedTokens) * (modelRatio * groupRatioInfo.GroupRatio))
		}
		if err != nil {
			return hosttypes.PriceData{}, err
		}
	} else if meta.ImagePriceRatio != 0 {
		if math.IsNaN(meta.ImagePriceRatio) || math.IsInf(meta.ImagePriceRatio, 0) || meta.ImagePriceRatio < 0 {
			return hosttypes.PriceData{}, fmt.Errorf("invalid image price ratio")
		}
		modelPrice *= meta.ImagePriceRatio
	}

	freeModel := !operation_setting.GetQuotaSetting().EnableFreeModelPreConsume &&
		(groupRatioInfo.GroupRatio == 0 || (usePrice && modelPrice == 0) || (!usePrice && modelRatio == 0))

	priceData := hosttypes.PriceData{
		FreeModel:            freeModel,
		ModelPrice:           modelPrice,
		ModelRatio:           modelRatio,
		CompletionRatio:      completionRatio,
		GroupRatioInfo:       groupRatioInfo,
		UsePrice:             usePrice,
		CacheRatio:           cacheRatio,
		ImageRatio:           imageRatio,
		AudioRatio:           audioRatio,
		AudioCompletionRatio: audioCompletionRatio,
		CacheCreationRatio:   cacheCreationRatio,
		CacheCreation5mRatio: cacheCreationRatio5m,
		CacheCreation1hRatio: cacheCreationRatio1h,
		QuotaToPreConsume:    preConsumedQuota,
	}
	if usePrice {
		for name, ratio := range meta.BillingRatios {
			priceData.AddOtherRatio(name, ratio)
		}
		var quota int
		if info.CNYQuote != nil {
			units := decimal.NewFromFloat(common.QuotaPerUnit)
			if meta.ImagePriceRatio != 0 {
				units = units.Mul(decimal.NewFromFloat(meta.ImagePriceRatio))
			}
			info.CNYFixedUnits = units
			units = priceData.ApplyOtherRatiosToDecimal(units)
			quota, err = common.QuotaFromDecimalStrict(info.CNYQuote.WholeQuota(units, groupRatioInfo.GroupRatio))
		} else {
			quota, err = common.QuotaFromFloatStrict(priceData.ApplyOtherRatiosToFloat(modelPrice * common.QuotaPerUnit * groupRatioInfo.GroupRatio))
		}
		if err != nil {
			return hosttypes.PriceData{}, err
		}
		priceData.QuotaToPreConsume = quota
	}

	if common.DebugEnabled {
		logger.LogDebug(c, "model_price_helper result: %s", priceData.ToSetting())
	}
	info.PriceData = priceData
	return priceData, nil
}

// ModelPriceHelperPerCall 按次/按量计费的 PriceHelper (MJ、Task)
func ModelPriceHelperPerCall(c *gin.Context, info *relaycommon.RelayInfo) (hosttypes.PriceData, error) {
	if billing_setting.MediaPricingFor(info.OriginModelName) != nil {
		return hosttypes.PriceData{}, fmt.Errorf("channel does not provide verified media usage")
	}
	groupRatioInfo, err := ResolveSaleRatio(c, info, info.GetChannelID())
	if err != nil {
		return hosttypes.PriceData{}, err
	}

	modelPrice, usePrice, err := resolveModelPrice(info, true)
	if err != nil {
		return hosttypes.PriceData{}, err
	}
	var modelRatio float64
	if info.CNYQuote != nil && !usePrice {
		modelRatio = info.CNYQuote.ModelRatio()
	} else if !usePrice {
		defaultPrice, ok := ratio_setting.GetDefaultModelPriceMap()[info.OriginModelName]
		if ok {
			modelPrice = defaultPrice
			usePrice = true
		} else {
			var ratioSuccess bool
			var matchName string
			modelRatio, ratioSuccess, matchName = ratio_setting.GetModelRatio(info.OriginModelName)
			if !ratioSuccess && !info.UserSetting.AcceptUnsetRatioModel {
				return hosttypes.PriceData{}, modelPriceNotConfiguredError(matchName, info.UserId)
			}
		}
	}

	// Token-priced tasks reserve half the model ratio.
	unitPrice := modelPrice
	if !usePrice {
		modelPrice = -1
		unitPrice = modelRatio / 2
	}
	var quota int
	if quote := info.CNYQuote; quote != nil {
		quota, err = common.QuotaFromDecimalStrict(quote.WholeQuota(quote.TaskUnits(), groupRatioInfo.GroupRatio))
	} else {
		quota, err = common.QuotaFromFloatStrict(unitPrice * common.QuotaPerUnit * groupRatioInfo.GroupRatio)
	}
	if err != nil {
		return hosttypes.PriceData{}, err
	}
	freeModel := !operation_setting.GetQuotaSetting().EnableFreeModelPreConsume && (groupRatioInfo.GroupRatio == 0 || unitPrice == 0)
	priceData := hosttypes.PriceData{
		FreeModel:      freeModel,
		ModelPrice:     modelPrice,
		ModelRatio:     modelRatio,
		UsePrice:       usePrice,
		Quota:          quota,
		GroupRatioInfo: groupRatioInfo,
	}
	info.PriceData = priceData
	return priceData, nil
}

func HasModelBillingConfig(modelName string) bool {
	if modelName == common.HyImageModel {
		_, err := hyImagePrice(&relaycommon.RelayInfo{OriginModelName: modelName}, hosttypes.GroupRatioInfo{GroupRatio: 1})
		return err == nil
	}
	if billing_setting.MediaPricingFor(modelName) != nil || billing_setting.HasValidVideoPricing(modelName) {
		return true
	}
	if _, ok := ratio_setting.GetModelPrice(modelName, false); ok {
		return true
	}
	if _, ok, _ := ratio_setting.GetModelRatio(modelName); ok {
		return true
	}
	if billing_setting.GetBillingMode(modelName) != billing_setting.BillingModeTieredExpr {
		return false
	}
	expr, ok := billing_setting.GetBillingExpr(modelName)
	return ok && strings.TrimSpace(expr) != ""
}

func modelPriceHelperTiered(c *gin.Context, info *relaycommon.RelayInfo, promptTokens int, meta *types.TokenCountMeta, groupRatioInfo hosttypes.GroupRatioInfo) (hosttypes.PriceData, error) {
	exprStr, ok := billing_setting.GetBillingExpr(info.OriginModelName)
	if !ok {
		return hosttypes.PriceData{}, fmt.Errorf("model %s is configured as tiered_expr but has no billing expression", info.OriginModelName)
	}

	estimatedCompletionTokens := meta.MaxTokens
	if estimatedCompletionTokens == 0 && groupRatioInfo.GroupRatio != 0 {
		estimatedCompletionTokens = defaultTieredPreConsumeMaxTokens
	}

	requestInput, err := ResolveIncomingBillingExprRequestInput(c, info)
	if err != nil {
		return hosttypes.PriceData{}, err
	}

	rawCost, trace, err := billingexpr.RunExprWithRequest(exprStr, billingexpr.TokenParams{
		P:   float64(promptTokens),
		C:   float64(estimatedCompletionTokens),
		Len: float64(promptTokens),
	}, requestInput)
	if err != nil {
		return hosttypes.PriceData{}, fmt.Errorf("model %s tiered expr run failed: %w", info.OriginModelName, err)
	}

	// Expression coefficients are $/1M tokens prices; convert to quota the same way per-call billing does.
	quotaBeforeGroup := rawCost / 1_000_000 * common.QuotaPerUnit
	preConsumedQuota, err := billingexpr.QuotaRoundStrict(quotaBeforeGroup * groupRatioInfo.GroupRatio)
	if err != nil {
		return hosttypes.PriceData{}, err
	}

	freeModel := false
	if !operation_setting.GetQuotaSetting().EnableFreeModelPreConsume {
		if groupRatioInfo.GroupRatio == 0 {
			preConsumedQuota = 0
			freeModel = true
		}
	}

	exprHash := billingexpr.ExprHashString(exprStr)
	snapshot := &billingexpr.BillingSnapshot{
		BillingMode:               billing_setting.BillingModeTieredExpr,
		ModelName:                 info.OriginModelName,
		ExprString:                exprStr,
		ExprHash:                  exprHash,
		GroupRatio:                groupRatioInfo.GroupRatio,
		EstimatedPromptTokens:     promptTokens,
		EstimatedCompletionTokens: estimatedCompletionTokens,
		EstimatedQuotaBeforeGroup: quotaBeforeGroup,
		EstimatedQuotaAfterGroup:  preConsumedQuota,
		EstimatedTier:             trace.MatchedTier,
		QuotaPerUnit:              common.QuotaPerUnit,
		ExprVersion:               billingexpr.ExprVersion(exprStr),
	}
	info.TieredBillingSnapshot = snapshot
	info.BillingRequestInput = &requestInput

	priceData := hosttypes.PriceData{
		FreeModel:         freeModel,
		GroupRatioInfo:    groupRatioInfo,
		QuotaToPreConsume: preConsumedQuota,
	}

	logger.LogDebug(c, "model_price_helper_tiered result: model=%s preConsume=%d quotaBeforeGroup=%.2f groupRatio=%.2f tier=%s", info.OriginModelName, preConsumedQuota, quotaBeforeGroup, groupRatioInfo.GroupRatio, trace.MatchedTier)

	info.PriceData = priceData
	return priceData, nil
}
