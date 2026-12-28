package governance

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/somnifex/wekbgo/internal/models/api"
	"github.com/somnifex/wekbgo/internal/types"
	"gorm.io/gorm"
)

type Attempt struct {
	ID              string          `json:"id"`
	Day             string          `json:"-"`
	ModelID         string          `json:"model_id"`
	ModelName       string          `json:"model_name"`
	ChannelID       string          `json:"channel_id"`
	StartedAt       time.Time       `json:"started_at"`
	Kind            types.ModelType `json:"kind"`
	Status          string          `json:"status"`
	Actor           string          `json:"actor"`
	KeyID           uint64          `json:"key_id"`
	Source          string          `json:"source"`
	TaskID          string          `json:"task_id,omitempty"`
	KnowledgeBaseID string          `json:"knowledge_base_id,omitempty"`
	KnowledgeID     string          `json:"knowledge_id,omitempty"`
	Documents       string          `json:"-"`
	Price           string          `json:"-"`
	Currency        string          `json:"currency"`
	Tokens          int64           `json:"tokens"`
	ReservedTokens  int64           `json:"reserved_tokens"`
	CostUnits       int64           `json:"-"`
	ReservedUnits   int64           `json:"-"`
	Cost            float64         `json:"cost" gorm:"-"`
	ReservedCost    float64         `json:"reserved_cost" gorm:"-"`
	AudioSeconds    float64         `json:"audio_seconds"`
}

// Rates are per million tokens. Keep billionths of a currency unit in SQL.
const units = 1e9

func charge(p *api.Price, input, output, read, write int64) (int64, error) {
	if p == nil {
		return 0, nil
	}
	read = min(read, input)
	write = min(write, input-read)
	cr, cw := p.CacheRead, p.CacheWrite
	if cr == 0 {
		cr = p.Input
	}
	if cw == 0 {
		cw = p.Input
	}
	value := math.Ceil((float64(input-read-write)*p.Input + float64(output)*p.Output + float64(read)*cr + float64(write)*cw) * 1000)
	if value < 0 || value >= math.MaxInt64 || math.IsNaN(value) {
		return 0, ErrInvalid
	}
	return int64(value), nil
}
func exceeds(used, increment, limit int64) bool { return limit > 0 && used > limit-increment }
func checkBudget(tx *gorm.DB, p Policy, a Attempt) error {
	type subtotal struct {
		Day, Currency         string
		Calls, Tokens, Amount int64
	}
	var rows []subtotal
	if err := tx.Table("model_daily_usage").Select("day,currency,sum(calls) calls,sum(tokens+reserved_tokens) tokens,sum(cost_units+reserved_units) amount").Where("day BETWEEN ? AND ?", a.Day[:7]+"-01", a.Day).Group("day,currency").Scan(&rows).Error; err != nil {
		return err
	}
	var month, day subtotal
	for _, r := range rows {
		month.Calls += r.Calls
		month.Tokens += r.Tokens
		if r.Currency == a.Currency {
			month.Amount += r.Amount
		}
		if r.Day == a.Day {
			day.Calls += r.Calls
			day.Tokens += r.Tokens
			if r.Currency == a.Currency {
				day.Amount += r.Amount
			}
		}
	}
	if a.Currency == "" && (p.DailyCost["CNY"]+p.DailyCost["USD"]+p.MonthlyCost["CNY"]+p.MonthlyCost["USD"] > 0) {
		return api.ErrBudget
	}
	if exceeds(month.Calls, 1, p.MonthlyCalls) || exceeds(day.Calls, 1, p.DailyCalls) || exceeds(day.Tokens, a.ReservedTokens, p.DailyTokens) || exceeds(month.Tokens, a.ReservedTokens, p.MonthlyTokens) || exceeds(day.Amount, a.ReservedUnits, int64(math.Round(p.DailyCost[a.Currency]*units))) || exceeds(month.Amount, a.ReservedUnits, int64(math.Round(p.MonthlyCost[a.Currency]*units))) {
		return api.ErrBudget
	}
	return nil
}
func (s *Service) Reserve(ctx context.Context, r api.Reservation) error {
	if r.ID == "" || r.Input < 0 || r.Output < 0 || r.Input > math.MaxInt64-r.Output {
		return ErrInvalid
	}
	scope := api.Scope(ctx)
	if purpose, _ := types.LLMCallMetadataFromContext(ctx); purpose != "" {
		scope.Source = purpose
	}
	actor, _ := types.PrincipalFromContext(ctx)
	caller := types.TaskInitiatorFromContext(ctx)
	docs, _ := json.Marshal(scope.Documents)
	price, err := json.Marshal(r.Price)
	if err != nil {
		return err
	}
	a := Attempt{ID: r.ID, ModelID: r.ModelID, ModelName: r.ModelName, ChannelID: r.ChannelID, Kind: r.Kind, Status: api.Pending, Actor: actor.StorageID(), KeyID: caller.APIKeyID, Source: scope.Source, TaskID: scope.Task, KnowledgeBaseID: scope.KB, KnowledgeID: scope.Document, Documents: string(docs), Price: string(price), ReservedTokens: r.Input + r.Output}
	if a.Source == "" {
		a.Source = "request"
	}
	if len(scope.Documents) > 1 {
		a.KnowledgeID = ""
		a.Actor = "wiki_batch"
		a.KeyID = 0
	}
	if r.Price != nil {
		a.Currency = strings.ToUpper(r.Price.Currency)
		if a.Currency == "" {
			a.Currency = "USD"
		}
		if a.Currency != "CNY" && a.Currency != "USD" {
			a.Currency = ""
		}
		worst := *r.Price
		worst.Input = max(worst.Input, worst.CacheRead, worst.CacheWrite)
		a.ReservedUnits, err = charge(&worst, r.Input, r.Output, 0, 0)
		if err != nil {
			return err
		}
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		p, err := readPolicy(tx, true)
		if err != nil {
			return err
		}
		a.StartedAt = s.now().UTC()
		a.Day = a.StartedAt.Format(time.DateOnly)
		if err := checkBudget(tx, p, a); err != nil {
			return err
		}
		if err := tx.Table("model_attempts").Create(&a).Error; err != nil {
			return err
		}
		return tx.Exec(`INSERT INTO model_daily_usage(day,model_id,model_name,currency,calls,reserved_tokens,reserved_units)
 VALUES (?,?,?,?,1,?,?) ON CONFLICT(day,model_id,currency) DO UPDATE SET
 model_name=excluded.model_name,calls=model_daily_usage.calls+1,reserved_tokens=model_daily_usage.reserved_tokens+excluded.reserved_tokens,reserved_units=model_daily_usage.reserved_units+excluded.reserved_units`, a.Day, a.ModelID, a.ModelName, a.Currency, a.ReservedTokens, a.ReservedUnits).Error
	})
}
func (s *Service) Settle(ctx context.Context, id string, result api.Settlement) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := readPolicy(tx, true); err != nil {
			return err
		}
		var a Attempt
		if err := tx.Table("model_attempts").Where("id=?", id).Take(&a).Error; err != nil {
			return err
		}
		if a.Status != api.Pending && (a.Status != api.Unknown || result.Status != api.Settled) {
			return nil
		}
		var calls, unknown, estimated, tokens, cost int64
		reserved, held := a.ReservedTokens, a.ReservedUnits
		switch result.Status {
		case api.Unknown:
			unknown = 1
			reserved, held = 0, 0
		case api.Cancelled:
			calls = -1
		case api.Estimated, api.Settled:
			if a.Status == api.Unknown {
				unknown = -1
			}
			if result.Status == api.Estimated {
				estimated = 1
			}
			var price *api.Price
			if err := json.Unmarshal([]byte(a.Price), &price); err != nil {
				return err
			}
			u := result.Usage
			input, output := int64(max(0, u.PromptTokens)), int64(max(0, u.CompletionTokens))
			if input > math.MaxInt64-output {
				return ErrInvalid
			}
			tokens = max(input+output, int64(u.TotalTokens))
			input = tokens - output
			var err error
			cost, err = charge(price, input, output, int64(max(0, u.CacheReadTokens, u.CachedTokens)), int64(max(0, u.CacheWriteTokens)))
			if err != nil {
				return err
			}
		default:
			return errors.New("unknown model settlement")
		}
		updated := tx.Exec(`UPDATE model_attempts SET status=?,tokens=?,cost_units=?,reserved_tokens=?,reserved_units=?,audio_seconds=? WHERE id=? AND status=?`, result.Status, tokens, cost, a.ReservedTokens-reserved, a.ReservedUnits-held, result.AudioSeconds, id, a.Status)
		if updated.Error != nil || updated.RowsAffected != 1 {
			return updated.Error
		}
		return tx.Exec(`UPDATE model_daily_usage SET calls=calls+?,estimated_calls=estimated_calls+?,unknown_calls=unknown_calls+?,tokens=tokens+?,reserved_tokens=reserved_tokens-?,cost_units=cost_units+?,reserved_units=reserved_units-?,audio_seconds=audio_seconds+? WHERE day=? AND model_id=? AND currency=?`, calls, estimated, unknown, tokens, reserved, cost, held, result.AudioSeconds, a.Day, a.ModelID, a.Currency).Error
	})
}
