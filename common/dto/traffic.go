package dto

type TrafficQuery struct {
	Host, Method, Query, Body, Path, Status string
	RespMin, RespMax                        int64
	Sort, Order                             string
	Page, Size                              int
}

type TrafficState struct {
	Enabled bool
	Proxy   string
}

type TrafficExchange struct {
	ID          string `json:"id"`
	TS          string `json:"ts"`
	Host        string `json:"host"`
	Method      string `json:"method"`
	URL         string `json:"url"`
	Status      int    `json:"status"`
	ContentType string `json:"content_type"`
	RespLen     int    `json:"resp_len"`
}

type TrafficPage struct {
	Available bool              `json:"-"`
	Enabled   bool              `json:"enabled"`
	Proxy     string            `json:"proxy"`
	Count     int               `json:"count"`
	Total     int               `json:"total"`
	Page      int               `json:"page"`
	Size      int               `json:"size"`
	Exchanges []TrafficExchange `json:"exchanges"`
}

type TrafficHost struct {
	Host  string `json:"host"`
	Count int    `json:"count"`
}

type TrafficDetail struct {
	Request  string `json:"req"`
	Response string `json:"resp"`
}

type TrafficPurge struct {
	Deleted   int64 `json:"deleted"`
	Reclaimed int64 `json:"reclaimed"`
}

// TrafficBlob is metadata for an already-open runtime-owned file.
type TrafficBlob struct {
	ID   uint64
	Hash string
	Size int64
}

// TrafficSearch uses zero-based pages and accepts a host, authority or URL.
type TrafficSearch struct {
	Host, Contains string
	BodyContains   string `json:"body_contains"`
	Limit, Page    int
}

// TrafficMatch is the compact result exposed by traffic_search.
type TrafficMatch struct {
	ID      string `json:"id"`
	Method  string `json:"method"`
	URL     string `json:"url"`
	Status  int    `json:"status"`
	RespLen int    `json:"resp_len"`
}

type TrafficChunk struct {
	Data  []byte
	Total int64
}
