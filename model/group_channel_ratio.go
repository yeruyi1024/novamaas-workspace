package model

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/schema"
)

var (
	ErrRatioConflict    = errors.New("version_conflict")
	ErrRatioMembership  = errors.New("membership_changed")
	ErrRatioChannel     = errors.New("channel_not_found")
	ErrRatioGroup       = errors.New("group_not_found")
	ErrInvalidSaleRatio = errors.New("invalid_ratio")
)

// Group names are case-sensitive Go map keys, even under MySQL's default collation.
type RatioGroupName string

func (RatioGroupName) GormDBDataType(db *gorm.DB, _ *schema.Field) string {
	if db.Dialector.Name() == "mysql" {
		return "varbinary(256)"
	}
	return "varchar(64)"
}

type GroupChannelRatio struct {
	GroupName RatioGroupName `gorm:"primaryKey"`
	ChannelID int            `gorm:"primaryKey;autoIncrement:false;index"`
	Ratio     *string
	Version   int64
	UpdatedBy int
	UpdatedAt int64 `gorm:"autoUpdateTime"`
}

// Reject decimals which would silently change on a round trip through the
// existing float64 pricing engine and the JSON API.
func ParseSaleRatio(raw string) (float64, error) {
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil || !(value > 0) || len(raw) > 512 {
		return 0, ErrInvalidSaleRatio
	}
	d, err := decimal.NewFromString(raw)
	if err != nil || !d.Equal(decimal.NewFromFloat(value)) {
		return 0, ErrInvalidSaleRatio
	}
	return value, nil
}

type ChannelSalePrice struct {
	ChannelID int      `json:"channel_id"`
	Name      string   `json:"name"`
	Status    int      `json:"status"`
	Ratio     *float64 `json:"ratio"`
	Source    string   `json:"source"`
	Version   int64    `json:"version"`
}

func (p *ChannelSalePrice) readRatio(raw *string) error {
	p.Source = "group"
	if raw == nil {
		return nil
	}
	v, err := ParseSaleRatio(*raw)
	if err != nil || p.Version < 1 {
		return errors.New("invalid stored channel price")
	}
	p.Ratio = &v
	p.Source = "channel"
	return nil
}

// Use the channel row, not abilities (one row per model, rebuilt on edits).
func ListChannelSalePrices(group string, page *common.PageInfo) ([]ChannelSalePrice, error) {
	q := DB.Model(&Channel{})
	switch DB.Dialector.Name() {
	case "mysql":
		q = q.Where("LOCATE(CAST(? AS BINARY), CAST(CONCAT(',', "+commonGroupCol+", ',') AS BINARY)) > 0", ","+group+",")
	case "postgres":
		q = q.Where("strpos(',' || "+commonGroupCol+" || ',', ?) > 0", ","+group+",")
	default:
		q = q.Where("instr(',' || "+commonGroupCol+" || ',', ?) > 0", ","+group+",")
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, err
	}
	page.Total = int(total)
	var rows []struct {
		ChannelID int
		Name      string
		Status    int
		Ratio     *string
		Version   int64
	}
	err := q.Select("channels.id AS channel_id, channels.name, channels.status, r.ratio, r.version").
		Joins("LEFT JOIN group_channel_ratios AS r ON r.channel_id = channels.id AND r.group_name = ?", group).
		Order("channels.id DESC").Offset(page.GetStartIdx()).Limit(page.PageSize).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	items := make([]ChannelSalePrice, 0, len(rows))
	for _, row := range rows {
		p := ChannelSalePrice{ChannelID: row.ChannelID, Name: row.Name, Status: row.Status, Version: row.Version}
		if err := p.readRatio(row.Ratio); err != nil {
			return nil, err
		}
		items = append(items, p)
	}
	return items, nil
}

// One statement checks the live membership, override and whether the first
// attempt must reserve real funds even on an inheriting channel.
func LookupChannelSalePrice(group string, id int) (ChannelSalePrice, bool, error) {
	var row struct {
		GroupsCSV string
		Ratio     *string
		Version   int64
		HasPrices bool
	}
	err := DB.Model(&Channel{}).Select("channels."+commonGroupCol+" AS groups_csv, r.ratio, r.version, EXISTS (SELECT 1 FROM group_channel_ratios WHERE group_name = ? AND ratio IS NOT NULL) AS has_prices", group).
		Joins("LEFT JOIN group_channel_ratios AS r ON r.channel_id = channels.id AND r.group_name = ?", group).
		Where("channels.id = ?", id).Take(&row).Error
	if err != nil {
		return ChannelSalePrice{}, false, err
	}
	if !slices.Contains(strings.Split(row.GroupsCSV, ","), group) {
		return ChannelSalePrice{}, false, ErrRatioMembership
	}
	p := ChannelSalePrice{ChannelID: id, Version: row.Version}
	err = p.readRatio(row.Ratio)
	return p, row.HasPrices, err
}

func SetChannelSalePrice(group string, id int, raw *string, version int64, actor int) (ChannelSalePrice, *string, error) {
	var previous *string
	p := ChannelSalePrice{ChannelID: id, Version: version + 1}
	if raw != nil {
		v, err := ParseSaleRatio(*raw)
		if err != nil {
			return p, nil, err
		}
		normalized := decimal.NewFromFloat(v).String()
		raw = &normalized
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		// Serialize with group deletion, including the initial default configuration.
		option := Option{Key: "GroupRatio", Value: ratio_setting.GroupRatio2JSONString()}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&option).Error; err != nil {
			return err
		}
		if err := lockForUpdate(tx).Where(&Option{Key: "GroupRatio"}).Take(&option).Error; err != nil {
			return err
		}
		var groups map[string]float64
		if err := common.UnmarshalJsonStr(option.Value, &groups); err != nil {
			return err
		}
		if _, exists := groups[group]; !exists {
			return ErrRatioGroup
		}
		var ch Channel
		err := lockForUpdate(tx).Select("id", "group").Take(&ch, id).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrRatioChannel
		}
		if err != nil {
			return err
		}
		if !slices.Contains(strings.Split(ch.Group, ","), group) {
			return ErrRatioMembership
		}
		key := GroupChannelRatio{GroupName: RatioGroupName(group), ChannelID: id}
		var old GroupChannelRatio
		if err := lockForUpdate(tx).Where(&key).Find(&old).Error; err != nil {
			return err
		}
		if old.Version != version {
			return ErrRatioConflict
		}
		previous = old.Ratio
		if version == 0 {
			key.Ratio = raw
			key.Version = 1
			key.UpdatedBy = actor
			result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&key)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return ErrRatioConflict
			}
		} else {
			result := tx.Model(&key).Where("version = ?", version).Updates(map[string]any{"ratio": raw, "version": p.Version, "updated_by": actor})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return ErrRatioConflict
			}
		}
		return p.readRatio(raw)
	})
	return p, previous, err
}

// Keep tombstones so a stale editor cannot revive a removed override.
func expireChannelPrices(query *gorm.DB) error {
	return query.Model(&GroupChannelRatio{}).Updates(map[string]any{"ratio": nil, "version": gorm.Expr("version + 1"), "updated_by": 0}).Error
}

func expireRemovedGroups(tx *gorm.DB, value string) error {
	var groups map[string]float64
	if err := common.UnmarshalJsonStr(value, &groups); err != nil {
		return err
	}
	keep := make([]string, 0, len(groups))
	for group := range groups {
		keep = append(keep, group)
	}
	q := tx.Where("group_name <> ?", "")
	if len(keep) > 0 {
		q = q.Where("group_name NOT IN ?", keep)
	}
	return expireChannelPrices(q)
}

// ChannelPricedModels only answers whether a fixed catalog quote would be
// misleading. The catalog must not select a route or disclose a channel rate.
func ChannelPricedModels(groups []string) (map[string]bool, error) {
	out := make(map[string]bool)
	if len(groups) == 0 {
		return out, nil
	}
	var names []string
	err := DB.Table("group_channel_ratios AS r").
		Joins("JOIN abilities AS a ON r.channel_id = a.channel_id AND r.group_name = a."+commonGroupCol).
		Where("r.group_name IN ? AND r.ratio IS NOT NULL AND a.enabled = ?", groups, true).
		Distinct().Pluck("a.model", &names).Error
	for _, name := range names {
		out[name] = true
	}
	return out, err
}
