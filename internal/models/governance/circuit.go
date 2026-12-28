package governance

import (
	"context"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Permit is bound to the revision that authorized it. Expired probes cannot
// clear a newer failure, even when a worker died during the half-open call.
type Permit struct {
	service               *Service
	policy                Policy
	model, channel, probe string
}

func (s *Service) Allow(ctx context.Context, p Policy, model, channel string) (*Permit, error) {
	permit := &Permit{service: s, policy: p, model: model, channel: channel}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		current, err := readPolicy(tx, true)
		if err != nil {
			return err
		}
		if p.Revision != current.Revision {
			return ErrRevision
		}
		if err := tx.Exec(`INSERT INTO model_circuits(model_id,channel_id,revision) VALUES (?,?,?) ON CONFLICT(model_id,channel_id) DO UPDATE SET failures=0,blocked_until=0,probe='',revision=excluded.revision WHERE model_circuits.revision<>excluded.revision`, model, channel, p.Revision).Error; err != nil {
			return err
		}
		var state struct{ BlockedUntil int64 }
		if err := tx.Table("model_circuits").Where("model_id=? AND channel_id=?", model, channel).Take(&state).Error; err != nil {
			return err
		}
		if state.BlockedUntil == 0 {
			return nil
		}
		now := s.now().Unix()
		if state.BlockedUntil > now {
			permit = nil
			return nil
		}
		permit.probe = uuid.NewString()
		return tx.Exec("UPDATE model_circuits SET blocked_until=?,probe=? WHERE model_id=? AND channel_id=?", now+int64(max(p.CooldownSeconds, 600)), permit.probe, model, channel).Error
	})
	return permit, err
}
func (p *Permit) Complete(ctx context.Context, transient bool) error {
	if p == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	db := p.service.db.WithContext(ctx).Table("model_circuits").Where("model_id=? AND channel_id=? AND revision=? AND probe=?", p.model, p.channel, p.policy.Revision, p.probe)
	if p.probe == "" {
		db = db.Where("blocked_until=0")
	}
	fields := map[string]any{"failures": 0, "blocked_until": 0, "probe": ""}
	if transient {
		fields["failures"] = gorm.Expr("failures+1")
		fields["blocked_until"] = gorm.Expr("CASE WHEN failures+1>=? THEN ? ELSE 0 END", p.policy.FailureThreshold, p.service.now().Unix()+int64(p.policy.CooldownSeconds))
	}
	return db.Updates(fields).Error
}
