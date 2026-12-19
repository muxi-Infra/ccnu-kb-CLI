package driver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"

	"ccnu-kb-cli/internal/client"
)

func startMockKBServer() *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, http.StatusOK, client.RootInfo{
			Service: "ccnu-kb-service",
			Version: "0.2.0-mock",
			AppMode: "full",
			Docs:    "/docs",
			OpenAPI: "/openapi.json",
		})
	})

	mux.HandleFunc("/v1/healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, client.HealthResponse{Status: "ok"})
	})

	mux.HandleFunc("/v1/readyz", func(w http.ResponseWriter, r *http.Request) {
		ver := "mock-ok"
		cols := 3
		dir := "/data/delivery"
		writeJSON(w, http.StatusOK, client.ReadyzResponse{
			OK:      true,
			AppMode: "full",
			Checks: map[string]client.ComponentCheck{
				"postgres":     {OK: true, Version: &ver},
				"es":           {OK: true, Version: &ver},
				"qdrant":       {OK: true, Collections: &cols},
				"minio":        {OK: true, Buckets: []string{"ccnu-kb"}},
				"delivery_dir": {OK: true, DeliveryDir: &dir},
			},
		})
	})

	knownAudiences := map[string]bool{
		"本科生": true,
		"研究生": true,
		"博士生": true,
		"教职工": true,
		"全校":  true,
	}

	mux.HandleFunc("/v1/search", func(w http.ResponseWriter, r *http.Request) {
		var req client.SearchRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, client.ErrorResponse{
				Code:    "validation_error",
				Message: "invalid search json",
			})
			return
		}
		// Mirror real server behavior: unknown audience (e.g. English "undergraduate") silently returns empty items.
		for _, aud := range req.Audiences {
			if !knownAudiences[aud] {
				writeJSON(w, http.StatusOK, client.SearchResponse{
					Items:      []client.SearchItem{},
					VectorUsed: true,
					TookMs:     5,
				})
				return
			}
		}

		pubDate := "2026-03-15"
		nextCur := "eyJwYWdlIjoyfQ=="
		snippet := "华中师范大学相关政策通知摘要片段..."
		pool := "core"
		if len(req.Pools) > 0 {
			pool = req.Pools[0]
		}
		docType := "notice"
		if len(req.DocTypes) > 0 {
			docType = req.DocTypes[0]
		}
		tier := 1
		if req.AuthorityMin != nil {
			tier = *req.AuthorityMin
		}
		writeJSON(w, http.StatusOK, client.SearchResponse{
			Items: []client.SearchItem{
				{
					ID:             "DOC-004049c93f0b2308",
					Title:          "华中师范大学相关管理办法与通知（Mock）",
					Summary:        "模拟返回的华中师范大学知识库检索结果，用于离线评测。",
					URL:            "https://jwc.ccnu.edu.cn/info/mock.htm",
					Snippet:        &snippet,
					PublishedDate:  &pubDate,
					KnowledgePool:  pool,
					DocTypeRefined: docType,
					AuthorityTier:  tier,
					Visibility:     "public",
					Score:          0.95,
				},
			},
			NextCursor: &nextCur,
			VectorUsed: true,
			TookMs:     12,
		})
	})

	mux.HandleFunc("/v1/records/", func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/v1/records/")
		if id == "" {
			writeJSON(w, http.StatusNotFound, client.ErrorResponse{
				Code:    "not_found",
				Message: "missing doc_id",
			})
			return
		}
		pubDate := "2026-03-15"
		// Build > 8500 runes so chunked reading (--max-chars 4000 --offset-chars 4000) returns real text.
		longContent := strings.Repeat("华中师范大学政策正文内容示例条款。", 600)
		writeJSON(w, http.StatusOK, client.RecordDetail{
			ID:             id,
			Title:          "华中师范大学文档记录 " + id,
			TitleRaw:       "华中师范大学文档记录 " + id,
			Summary:        "文档摘要：模拟华中师范大学知识库记录详情。",
			Content:        longContent,
			URL:            "https://jwc.ccnu.edu.cn/info/" + id + ".htm",
			PublishedDate:  &pubDate,
			KnowledgePool:  "core",
			DocType:        "notice",
			DocTypeRefined: "notice",
			AuthorityTier:  1,
			Visibility:     "public",
			Source:         "jwc",
			Host:           "jwc.ccnu.edu.cn",
			Audience:       []string{"本科生"},
			KeyFacts:       []string{"生效时间：2026年春季学期"},
			Attachments:    []client.AttachmentInfo{},
		})
	})

	return httptest.NewServer(mux)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Request-ID", "eval-mock-req")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
