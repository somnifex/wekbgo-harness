// Package governance maintains the standalone model budget. The singleton policy
// row serializes reservations across all processes. HTTP is always outside a tx.
package governance

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Service struct {
	db  *gorm.DB
	now func() time.Time
}

func New(db *gorm.DB) *Service { return &Service{db: db, now: time.Now} }

var ErrRevision = errors.New("model policy revision conflict")
var ErrInvalid = errors.New("invalid model policy")

type Policy struct {
	Revision         int64               `json:"revision"`
	DailyTokens      int64               `json:"daily_tokens"`
	MonthlyTokens    int64               `json:"monthly_tokens"`
	DailyCalls       int64               `json:"daily_calls"`
	MonthlyCalls     int64               `json:"monthly_calls"`
	DailyCost        map[string]float64  `json:"daily_cost"`
	MonthlyCost      map[string]float64  `json:"monthly_cost"`
	Fallbacks        map[string][]string `json:"fallbacks"`
	FailureThreshold int                 `json:"failure_threshold"`
	CooldownSeconds  int                 `json:"cooldown_seconds"`
}

func (p *Policy) normalize() error {
	if p.FailureThreshold == 0 {
		p.FailureThreshold = 3
	}
	if p.CooldownSeconds == 0 {
		p.CooldownSeconds = 60
	}
	if p.Revision < 1 || p.DailyTokens < 0 || p.MonthlyTokens < 0 || p.DailyCalls < 0 || p.MonthlyCalls < 0 || p.FailureThreshold < 1 || p.FailureThreshold > 1000 || p.CooldownSeconds < 1 || p.CooldownSeconds > 86400 {
		return ErrInvalid
	}
	if p.DailyCost == nil {
		p.DailyCost = map[string]float64{}
	}
	if p.MonthlyCost == nil {
		p.MonthlyCost = map[string]float64{}
	}
	for _, limits := range []map[string]float64{p.DailyCost, p.MonthlyCost} {
		for currency, val := range limits {
			if (currency != "CNY" && currency != "USD") || math.IsNaN(val) || val < 0 || val > 1e9 || val > 0 && val < 1e-9 {
				return ErrInvalid
			}
		}
	}
	normalized := map[string][]string{}
	for primary, ids := range p.Fallbacks {
		if strings.TrimSpace(primary) == "" || strings.TrimSpace(primary) != primary {
			return ErrInvalid
		}
		seen := map[string]bool{primary: true}
		for _, id := range ids {
			id = strings.TrimSpace(id)
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			normalized[primary] = append(normalized[primary], id)
		}
		if len(normalized[primary]) > 5 {
			return ErrInvalid
		}
	}
	p.Fallbacks = normalized
	return nil
}
func readPolicy(db *gorm.DB, lock bool) (Policy, error) {
	var row struct {
		Revision int64
		Policy   string
	}
	if lock {
		if db.Dialector.Name() == "sqlite" {
			if err := db.Exec("UPDATE model_policy SET revision=revision WHERE id=1").Error; err != nil {
				return Policy{}, err
			}
		} else {
			db = db.Clauses(clause.Locking{Strength: "UPDATE"})
		}
	}
	if err := db.Table("model_policy").Where("id=1").Take(&row).Error; err != nil {
		return Policy{}, err
	}
	var p Policy
	if err := json.Unmarshal([]byte(row.Policy), &p); err != nil {
		return p, err
	}
	p.Revision = row.Revision
	return p, p.normalize()
}
func (s *Service) Policy(ctx context.Context) (Policy, error) {
	return readPolicy(s.db.WithContext(ctx), false)
}
func (s *Service) Update(ctx context.Context, p Policy) (Policy, error) {
	if err := p.normalize(); err != nil {
		return p, err
	}
	p.Revision++
	raw, err := json.Marshal(p)
	if err != nil {
		return p, err
	}
	res := s.db.WithContext(ctx).Exec("UPDATE model_policy SET revision=?,policy=? WHERE id=1 AND revision=?", p.Revision, string(raw), p.Revision-1)
	if res.Error != nil {
		return p, res.Error
	}
	if res.RowsAffected != 1 {
		return p, ErrRevision
	}
	return p, nil
}
