package client

import "time"

// CallMeta records response metadata useful for envelopes and verbose logging.
type CallMeta struct {
	StatusCode int
	RequestID  string
	Duration   time.Duration
}

// ErrorResponse matches ccnu-kb-service's unified error body and FastAPI's fallback detail.
type ErrorResponse struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id"`
	Detail    any    `json:"detail,omitempty"`
}

// RootInfo matches GET /.
type RootInfo struct {
	Service string `json:"service"`
	Version string `json:"version"`
	AppMode string `json:"app_mode"`
	Docs    string `json:"docs"`
	OpenAPI string `json:"openapi"`
}

// HealthResponse matches GET /v1/healthz.
type HealthResponse struct {
	Status string `json:"status"`
}

// ComponentCheck matches ReadyzResponse.checks[name].
type ComponentCheck struct {
	OK          bool     `json:"ok"`
	Error       *string  `json:"error"`
	Version     *string  `json:"version"`
	Collections *int     `json:"collections"`
	Buckets     []string `json:"buckets"`
	DeliveryDir *string  `json:"delivery_dir"`
}

// ReadyzResponse matches GET /v1/readyz (both 200 and 503).
type ReadyzResponse struct {
	OK      bool                      `json:"ok"`
	AppMode string                    `json:"app_mode"`
	Checks  map[string]ComponentCheck `json:"checks"`
}

// KeywordSpec matches SearchRequest.keywords.
type KeywordSpec struct {
	All     []string `json:"all,omitempty"`
	Any     []string `json:"any,omitempty"`
	Exclude []string `json:"exclude,omitempty"`
	Phrases []string `json:"phrases,omitempty"`
}

// SearchRequest matches POST /v1/search request body.
type SearchRequest struct {
	Q            *string      `json:"q,omitempty"`
	Keywords     *KeywordSpec `json:"keywords,omitempty"`
	Pools        []string     `json:"pools,omitempty"`
	DocTypes     []string     `json:"doc_types,omitempty"`
	Audiences    []string     `json:"audiences,omitempty"`
	AuthorityMin *int         `json:"authority_min,omitempty"`
	PageSize     int          `json:"page_size,omitempty"`
	Cursor       *string      `json:"cursor,omitempty"`
}

// SearchItem matches SearchResponse.items[i].
type SearchItem struct {
	ID             string  `json:"id"`
	Title          string  `json:"title"`
	Summary        string  `json:"summary"`
	URL            string  `json:"url"`
	Snippet        *string `json:"snippet"`
	PublishedDate  *string `json:"published_date"`
	KnowledgePool  string  `json:"knowledge_pool"`
	DocTypeRefined string  `json:"doc_type_refined"`
	AuthorityTier  int     `json:"authority_tier"`
	Visibility     string  `json:"visibility"`
	Score          float64 `json:"score"`
}

// SearchResponse matches POST /v1/search response body.
type SearchResponse struct {
	Items      []SearchItem `json:"items"`
	NextCursor *string      `json:"next_cursor"`
	Truncated  bool         `json:"truncated"`
	VectorUsed bool         `json:"vector_used"`
	TookMs     int          `json:"took_ms"`
}

// RecordRef matches RecordRelations.parent and RecordRelations.outbound[i].
type RecordRef struct {
	ID            string  `json:"id"`
	Title         string  `json:"title"`
	URL           string  `json:"url"`
	PublishedDate *string `json:"published_date"`
}

// AttachmentInfo matches RecordDetail.attachments[i].
type AttachmentInfo struct {
	Name        string  `json:"name"`
	URL         string  `json:"url"`
	Status      string  `json:"status"`
	HasText     bool    `json:"has_text"`
	RecordID    *string `json:"record_id"`
	Title       *string `json:"title"`
	ParseStatus *string `json:"parse_status"`
}

// SeriesMember matches SeriesInfo.members[i].
type SeriesMember struct {
	ID            string  `json:"id"`
	Title         string  `json:"title"`
	PublishedDate *string `json:"published_date"`
	IsLatest      bool    `json:"is_latest"`
}

// SeriesInfo matches RecordRelations.series.
type SeriesInfo struct {
	SeriesID    string         `json:"series_id"`
	Size        int            `json:"size"`
	LatestDocID string         `json:"latest_doc_id"`
	Members     []SeriesMember `json:"members"`
}

// RecordRelations matches RecordDetail.relations.
type RecordRelations struct {
	Parent              *RecordRef  `json:"parent"`
	Orphan              bool        `json:"orphan"`
	Series              *SeriesInfo `json:"series"`
	LatestInSeriesDocID *string     `json:"latest_in_series_doc_id"`
	OutboundDocIDs      []string    `json:"outbound_doc_ids"`
	Outbound            []RecordRef `json:"outbound"`
}

// RecordDetail matches GET /v1/records/{doc_id}.
type RecordDetail struct {
	ID             string           `json:"id"`
	Title          string           `json:"title"`
	TitleRaw       string           `json:"title_raw"`
	Summary        string           `json:"summary"`
	Content        string           `json:"content"`
	URL            string           `json:"url"`
	PublishedDate  *string          `json:"published_date"`
	KnowledgePool  string           `json:"knowledge_pool"`
	DocType        string           `json:"doc_type"`
	DocTypeRefined string           `json:"doc_type_refined"`
	AuthorityTier  int              `json:"authority_tier"`
	Visibility     string           `json:"visibility"`
	Source         string           `json:"source"`
	Host           string           `json:"host"`
	Audience       []string         `json:"audience"`
	TopicTags      []string         `json:"topic_tags"`
	KeyFacts       []string         `json:"key_facts"`
	ParseStatus    *string          `json:"parse_status"`
	ContentHash    string           `json:"content_hash"`
	Attachments    []AttachmentInfo `json:"attachments"`
	Relations      RecordRelations  `json:"relations"`
}
