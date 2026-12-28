package repository

import (
	"context"
	"errors"
	"github.com/somnifex/wekbgo/internal/types"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"strings"
	"testing"
	"time"
)

func TestWikiClaimEpochAndSiblings(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&types.TaskPendingOp{}); err != nil {
		t.Fatal(err)
	}
	r := &taskPendingOpsRepository{db}
	ctx := context.Background()
	key := strings.Repeat("索", 180)
	enqueue := func() {
		if err := r.Enqueue(ctx, &types.TaskPendingOp{TaskType: "wiki:ingest", Scope: "knowledge_base", ScopeID: "k", Op: "ingest", DedupKey: key}); err != nil {
			t.Fatal(err)
		}
	}
	enqueue()
	enqueue()
	claim := func(at time.Time) []*types.TaskPendingOp {
		rows, err := r.ClaimKnowledge(ctx, "wiki:ingest", "knowledge_base", "k", key, at)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	a := claim(time.Now().Add(-time.Hour))
	if len(a) != 2 || a[0].ClaimEpoch != 1 {
		t.Fatal(a)
	}
	enqueue()
	if len(claim(time.Now().Add(-time.Hour))) != 0 {
		t.Fatal("fresh sibling split")
	}
	b := claim(time.Now().UTC().Add(time.Hour))
	if len(b) != 3 || b[0].ClaimEpoch != 2 {
		t.Fatal(b)
	}
	if err := CheckClaimUpdate(ClaimedPendingOp(db, a[0]).Delete(&types.TaskPendingOp{})); !errors.Is(err, ErrClaimLost) {
		t.Fatal(err)
	}
}
func TestWikiDrainAcrossBatch(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&types.TaskPendingOp{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`CREATE TABLE knowledges(id TEXT PRIMARY KEY,knowledge_base_id TEXT,parse_status TEXT,deleted_at DATETIME,pending_subtasks_count INTEGER,updated_at DATETIME,error_message TEXT,processed_at DATETIME);INSERT INTO knowledges VALUES('d','k','finalizing',NULL,2,NULL,NULL,NULL)`).Error; err != nil {
		t.Fatal(err)
	}
	r := &taskPendingOpsRepository{db}
	ctx := context.Background()
	var rows []types.TaskPendingOp
	for range 501 {
		rows = append(rows, types.TaskPendingOp{TaskType: "wiki:ingest", Scope: "knowledge_base", ScopeID: "k", Op: "ingest", DedupKey: "d", Payload: []byte("{}")})
	}
	if err := db.CreateInBatches(rows, 80).Error; err != nil {
		t.Fatal(err)
	}
	keys, err := r.DrainUnclaimedAndRelease(ctx, "wiki:ingest", "knowledge_base", "k", "ingest", time.Now().Add(-time.Hour))
	if err != nil || len(keys) != 1 {
		t.Fatalf("%v %v", keys, err)
	}
	var n int
	db.Raw("SELECT pending_subtasks_count FROM knowledges").Scan(&n)
	if n != 1 {
		t.Fatalf("released more than once: %d", n)
	}
}
