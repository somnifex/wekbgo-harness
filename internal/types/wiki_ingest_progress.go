package types

import "time"

type WikiPageContribution struct {
	PageID          string      `gorm:"primaryKey" json:"-"`
	KnowledgeBaseID string      `json:"-"`
	KnowledgeID     string      `gorm:"primaryKey" json:"knowledge_id"`
	SourceRevision  string      `json:"-"`
	Title           string      `json:"title,omitempty"`
	Content         string      `json:"content"`
	ChunkRefs       StringArray `json:"-" gorm:"type:text"`
	UpdatedAt       time.Time   `json:"-"`
}

type WikiIngestPlan struct {
	PendingOpID                        int64 `gorm:"primaryKey;autoIncrement:false"`
	KnowledgeBaseID, KnowledgeID       string
	SourceAttempt                      int
	SourceRevision                     string
	FormatVersion, Attempts, LockWaits int
	Language, Payload                  string
	ModelCalls, ReportedCalls          int
	Tokens                             int64
	UpdatedAt                          time.Time
}

type WikiPageProgress struct {
	PendingOpID                                 int64  `gorm:"primaryKey;autoIncrement:false"`
	Slug                                        string `gorm:"primaryKey"`
	PageID                                      string
	Version                                     int
	ContributionVersion                         int64
	Attempts                                    int
	Correction, Applied, EffectsDone, HandedOff bool
}

func (WikiPageProgress) TableName() string { return "wiki_ingest_page_progress" }

type WikiIngestMapStep struct {
	PendingOpID    int64  `gorm:"primaryKey;autoIncrement:false"`
	SourceAttempt  int    `gorm:"primaryKey;autoIncrement:false"`
	SourceRevision string `gorm:"primaryKey"`
	Stage          string `gorm:"primaryKey"`
	Segment        int    `gorm:"primaryKey;autoIncrement:false"`
	ModelID        string `gorm:"primaryKey"`
	RequestDigest  string `gorm:"primaryKey"`
	Payload        string
}

type WikiIngestResult struct {
	KnowledgeBaseID string    `gorm:"primaryKey" json:"-"`
	KnowledgeID     string    `gorm:"primaryKey" json:"knowledge_id"`
	SourceAttempt   int       `gorm:"primaryKey;autoIncrement:false" json:"-"`
	SourceRevision  string    `gorm:"primaryKey" json:"-"`
	WikiStatus      string    `json:"wiki_status"`
	Attempts        int       `json:"attempts"`
	FailCount       int       `json:"fail_count"`
	ModelCalls      int       `json:"model_calls"`
	ReportedCalls   int       `json:"reported_calls"`
	Tokens          int64     `json:"tokens"`
	PageRetries     int       `json:"page_retries"`
	PagesDone       int       `json:"pages_done"`
	PagesTotal      int       `json:"pages_total"`
	LastError       string    `json:"last_error"`
	Snapshot        string    `json:"-"`
	UpdatedAt       time.Time `json:"-"`
}

type WikiRecoverySnapshot struct {
	Plan  WikiIngestPlan
	Pages []WikiPageProgress
	Steps []WikiIngestMapStep
}

type WikiDocument struct {
	WikiIngestResult `gorm:"embedded"`
	Title            string     `json:"title"`
	ParseStatus      string     `json:"parse_status"`
	WikiUpdatedAt    *time.Time `json:"wiki_updated_at,omitempty"`
	CanRetry         bool       `json:"can_retry"`
}
type WikiDocuments struct {
	Documents   []WikiDocument `json:"documents"`
	Total       int64          `json:"total"`
	FailedTotal int64          `json:"failed_total"`
}
