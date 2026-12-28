package governance

import (
	"context"
	"gorm.io/gorm"
	"time"
)

type Usage struct {
	ModelID        string  `json:"model_id,omitempty"`
	ModelName      string  `json:"model_name,omitempty"`
	Currency       string  `json:"currency"`
	Calls          int64   `json:"calls"`
	EstimatedCalls int64   `json:"estimated_calls"`
	UnknownCalls   int64   `json:"unknown_calls"`
	Tokens         int64   `json:"tokens"`
	ReservedTokens int64   `json:"reserved_tokens"`
	CostUnits      int64   `json:"-"`
	ReservedUnits  int64   `json:"-"`
	Cost           float64 `json:"cost" gorm:"-"`
	ReservedCost   float64 `json:"reserved_cost" gorm:"-"`
	AudioSeconds   float64 `json:"audio_seconds"`
}
type Report struct {
	Start  string    `json:"start"`
	End    string    `json:"end"`
	Totals []Usage   `json:"totals"`
	Models []Usage   `json:"models"`
	Recent []Attempt `json:"recent"`
}

func (s *Service) Report(ctx context.Context, start, end string, limit int) (Report, error) {
	if end == "" {
		end = s.now().UTC().Format(time.DateOnly)
	}
	to, err := time.Parse(time.DateOnly, end)
	if err != nil {
		return Report{}, ErrInvalid
	}
	if start == "" {
		start = to.AddDate(0, 0, -29).Format(time.DateOnly)
	}
	from, err := time.Parse(time.DateOnly, start)
	if err != nil || from.After(to) || from.Before(to.AddDate(0, 0, -92)) || limit < 1 || limit > 100 {
		return Report{}, ErrInvalid
	}
	out := Report{Start: start, End: end, Models: []Usage{}, Totals: []Usage{}, Recent: []Attempt{}}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, byModel := range []bool{false, true} {
			cols := "currency,SUM(calls) calls,SUM(tokens) tokens,SUM(reserved_tokens) reserved_tokens,SUM(cost_units) cost_units,SUM(reserved_units) reserved_units,SUM(estimated_calls) estimated_calls,SUM(unknown_calls) unknown_calls,SUM(audio_seconds) audio_seconds"
			group := "currency"
			dest := &out.Totals
			if byModel {
				group = "currency,model_id"
				cols += ",model_id,MAX(model_name) model_name"
				dest = &out.Models
			}
			if err := tx.Table("model_daily_usage").Select(cols).Where("day BETWEEN ? AND ?", start, end).Group(group).Order(group).Scan(dest).Error; err != nil {
				return err
			}
			for i := range *dest {
				v := &(*dest)[i]
				v.Cost = float64(v.CostUnits) / units
				v.ReservedCost = float64(v.ReservedUnits) / units
			}
		}
		if err := tx.Table("model_attempts").Where("day BETWEEN ? AND ?", start, end).Order("day DESC, started_at DESC, id").Limit(limit).Find(&out.Recent).Error; err != nil {
			return err
		}
		for i := range out.Recent {
			v := &out.Recent[i]
			v.Cost = float64(v.CostUnits) / units
			v.ReservedCost = float64(v.ReservedUnits) / units
		}
		return nil
	})
	return out, err
}
