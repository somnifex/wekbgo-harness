// Package search provides a per-vault hybrid SQLite index.
package search

type Document struct {
	Path, Revision, Title string
	Tags                  []string
	Pages                 []Page
}

type TableGeometry struct {
	Box   []float64
	Cells [][][]float64
}

type Page struct {
	Geometry     []TableGeometry
	Continuation []CellPart
	OmitTables   bool
	Page         int
	Text, Sheet  string
	Review       bool
	Tables       [][][]string
	Headers      []string
	HeaderRows   int
	Inherited    map[int]map[int]string
	Regions      []Region
}

type Region struct {
	Manual                 bool
	Offset                 int
	Caption, Context       string
	Kind, Text, Attachment string
	Box                    []float64
	Review                 bool
}

type Span struct {
	Page  int `json:"page"`
	Start int `json:"start"`
	End   int `json:"end"`
}

type CellPart struct {
	Page   int    `json:"page"`
	Table  int    `json:"table"`
	Row    int    `json:"row"`
	Column int    `json:"column"`
	Text   string `json:"text"`
}

type Source struct {
	Manual        bool        `json:"manual,omitempty"`
	Caption       string      `json:"caption,omitempty"`
	Generated     bool        `json:"generated,omitempty"`
	Related       []string    `json:"related,omitempty"`
	FigureContext string      `json:"figureContext,omitempty"`
	TableBox      []float64   `json:"tableBox,omitempty"`
	CellBoxes     [][]float64 `json:"cellBoxes,omitempty"`
	CellParts     []CellPart  `json:"cellParts,omitempty"`
	Kind          string      `json:"kind,omitempty"`
	Attachment    string      `json:"attachment,omitempty"`
	Box           []float64   `json:"box,omitempty"`
	Table         int         `json:"table,omitempty"`
	Row           int         `json:"row,omitempty"`
	Headers       []string    `json:"headers,omitempty"`
	Cells         []string    `json:"cells,omitempty"`
}

type Query struct {
	Query, Folder, Tag string
	Limit              int
	Extensions         []string
	KeywordsOnly       bool
}

type Result struct {
	Results []Hit  `json:"results"`
	Mode    string `json:"mode"`
	Warning string `json:"warning,omitempty"`
}

type Hit struct {
	Source
	ParentID  int64    `json:"parentId,omitempty"`
	Context   string   `json:"context,omitempty"`
	Sources   []Span   `json:"sources,omitempty"`
	Path      string   `json:"path"`
	Revision  string   `json:"revision"`
	Title     string   `json:"title"`
	Heading   string   `json:"heading,omitempty"`
	Page      int      `json:"page"`
	Sheet     string   `json:"sheet,omitempty"`
	Snippet   string   `json:"snippet"`
	StartLine int      `json:"startLine"`
	EndLine   int      `json:"endLine"`
	Start     int      `json:"start"`
	End       int      `json:"end"`
	Score     float64  `json:"score"`
	Channels  []string `json:"channels"`
}
