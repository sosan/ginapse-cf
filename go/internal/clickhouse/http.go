package clickhouse

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// httpQuerier — Querier over the ClickHouse HTTP API. Statements go in the
// POST body; bound parameters become param_* query args; INSERT rows go as a
// JSONEachRow body with the statement in the `query` arg. Results are read as
// JSONEachRow (one JSON object per line).
type httpQuerier struct {
	baseURL  string
	user     string
	password string
	client   *http.Client
}

var _ Querier = (*httpQuerier)(nil)

func (h *httpQuerier) Close() error {
	h.client.CloseIdleConnections()
	return nil
}

func (h *httpQuerier) endpointIn(database string, params map[string]string) string {
	values := url.Values{}
	values.Set("database", database)
	for k, v := range params {
		values.Set(k, v)
	}
	return h.baseURL + "/?" + values.Encode()
}

// do sends a statement in the body, or data for a query passed as the `query`
// parameter (INSERT ... FORMAT JSONEachRow).
func (h *httpQuerier) do(ctx context.Context, database, query string, params map[string]string, data string) (string, error) {
	values := map[string]string{}
	for k, v := range params {
		values["param_"+k] = v
	}
	var body io.Reader
	if data != "" {
		values["query"] = query
		body = strings.NewReader(data)
	} else {
		body = strings.NewReader(query)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.endpointIn(database, values), body)
	if err != nil {
		return "", err
	}
	req.Header.Set("X-ClickHouse-User", h.user)
	if h.password != "" {
		req.Header.Set("X-ClickHouse-Key", h.password)
	}
	if data != "" {
		req.Header.Set("Content-Type", "application/json")
	} else {
		req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("clickhouse request: %w", err)
	}
	defer resp.Body.Close()
	payload, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("clickhouse %s: %s", resp.Status, strings.TrimSpace(string(payload)))
	}
	return string(payload), nil
}

func (h *httpQuerier) Exec(ctx context.Context, database, query string, params map[string]string) error {
	_, err := h.do(ctx, database, query, params, "")
	return err
}

func (h *httpQuerier) ExecData(ctx context.Context, database, query, data string) error {
	_, err := h.do(ctx, database, query, nil, data)
	return err
}

func (h *httpQuerier) SelectMaps(ctx context.Context, database, query string, params map[string]string) ([]map[string]any, error) {
	if !strings.Contains(query, "FORMAT ") {
		query += " FORMAT JSONEachRow"
	}
	text, err := h.do(ctx, database, query, params, "")
	if err != nil {
		return nil, err
	}
	return decodeJSONEachRow(text)
}

func (h *httpQuerier) ScalarInt(ctx context.Context, database, query string, params map[string]string) (int64, error) {
	rows, err := h.SelectMaps(ctx, database, query, params)
	if err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, nil
	}
	for _, v := range rows[0] {
		return toInt64(v), nil
	}
	return 0, nil
}

// decodeJSONEachRow — one JSON object per line into maps.
func decodeJSONEachRow(text string) ([]map[string]any, error) {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	out := make([]map[string]any, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var row map[string]any
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			return nil, fmt.Errorf("clickhouse: decode row: %w", err)
		}
		out = append(out, row)
	}
	return out, nil
}
