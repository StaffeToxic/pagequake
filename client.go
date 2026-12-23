package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const maxBody = 16 << 20

var (
	errLoop     = errors.New("walk did not terminate")
	linkNextRel = regexp.MustCompile(`<([^>]*)>[^,]*;\s*rel="?next"?`)
)

// StatusError is an unexpected HTTP status returned by the API.
type StatusError struct {
	Method, URL string
	Code        int
	RetryAfter  time.Duration
}

func (e *StatusError) Error() string { return fmt.Sprintf("%s %s: HTTP %d", e.Method, e.URL, e.Code) }

// Client performs the list, create and delete calls described by a Config.
type Client struct {
	cfg  *Config
	http *http.Client
	n    int64
}

func newClient(cfg *Config) *Client {
	return &Client{cfg: cfg, n: time.Now().UnixNano(), http: &http.Client{
		Timeout: 15 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if req.URL.Host != via[0].URL.Host || len(via) > 5 {
				return errors.New("refusing redirect to another host")
			}
			return nil
		},
	}}
}

// do retries when the API answers 429: being throttled says nothing about pagination.
func (c *Client) do(ctx context.Context, method, target string, body []byte) (any, http.Header, error) {
	for attempt := 0; ; attempt++ {
		v, h, err := c.doOnce(ctx, method, target, body)
		var se *StatusError
		if !errors.As(err, &se) || se.Code != http.StatusTooManyRequests || attempt == 3 {
			return v, h, err
		}
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-time.After(se.RetryAfter):
		}
	}
}

func retryAfter(h http.Header) time.Duration {
	s, err := strconv.Atoi(h.Get("Retry-After"))
	if err != nil || s < 0 {
		s = 1
	}
	return time.Duration(min(s, 30)) * time.Second
}

func (c *Client) doOnce(ctx context.Context, method, target string, body []byte) (any, http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range c.cfg.Headers {
		req.Header.Set(k, v)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxBody))
	if err != nil {
		return nil, nil, err
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return nil, nil, &StatusError{method, target, res.StatusCode, retryAfter(res.Header)}
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, res.Header, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber() // large integer ids must not be rounded
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, nil, fmt.Errorf("%s %s: invalid JSON: %w", method, target, err)
	}
	return v, res.Header, nil
}

func lookup(v any, path string) (any, bool) {
	if path == "" {
		return v, true
	}
	for key := range strings.SplitSeq(path, ".") {
		m, ok := v.(map[string]any)
		if !ok {
			return nil, false
		}
		if v, ok = m[key]; !ok {
			return nil, false
		}
	}
	return v, true
}

func scalar(v any) (string, bool) {
	switch t := v.(type) {
	case string:
		return t, true
	case json.Number:
		return t.String(), true
	}
	return "", false
}

func (c *Client) fill(body []byte) []byte {
	c.n++
	return bytes.ReplaceAll(body, []byte("{{n}}"), []byte(strconv.FormatInt(c.n, 10)))
}

func (c *Client) update(ctx context.Context, id string) error {
	target := c.cfg.BaseURL + strings.ReplaceAll(c.cfg.Update.Path, "{id}", url.PathEscape(id))
	if _, _, err := c.do(ctx, c.cfg.Update.Method, target, c.fill(c.cfg.Update.Body)); err != nil {
		return fmt.Errorf("update: %w", err)
	}
	return nil
}

func (c *Client) create(ctx context.Context) (string, error) {
	body := c.fill(c.cfg.Create.Body)
	v, _, err := c.do(ctx, c.cfg.Create.Method, c.cfg.BaseURL+c.cfg.Create.Path, body)
	if err != nil {
		return "", fmt.Errorf("create: %w", err)
	}
	raw, _ := lookup(v, c.cfg.Create.ID)
	id, ok := scalar(raw)
	if !ok || id == "" {
		return "", fmt.Errorf("create: no id at %q in the response", c.cfg.Create.ID)
	}
	return id, nil
}

func (c *Client) remove(ctx context.Context, id string) error {
	target := c.cfg.BaseURL + strings.ReplaceAll(c.cfg.Delete.Path, "{id}", url.PathEscape(id))
	_, _, err := c.do(ctx, c.cfg.Delete.Method, target, nil)
	if err != nil {
		return fmt.Errorf("delete: %w", err)
	}
	return nil
}

func (c *Client) firstURL() (*url.URL, error) {
	u, err := url.Parse(c.cfg.BaseURL + c.cfg.List.Path)
	if err != nil {
		return nil, err
	}
	l := c.cfg.List
	q := u.Query()
	q.Set(l.LimitParam, strconv.Itoa(l.Limit))
	switch l.Style {
	case "page":
		q.Set(l.Param, strconv.Itoa(c.pageNumber(0)))
	case "offset":
		q.Set(l.Param, "0")
	}
	u.RawQuery = q.Encode()
	return u, nil
}

func (c *Client) pageNumber(index int) int {
	if c.cfg.List.FirstPage != nil {
		return *c.cfg.List.FirstPage + index
	}
	return index + 1
}

// next returns the URL of the following page, or nil at the end of the collection.
func (c *Client) next(cur *url.URL, body any, h http.Header, pages, items, total int) (*url.URL, error) {
	l := c.cfg.List
	u := *cur
	q := u.Query()
	switch l.Style {
	case "page", "offset":
		if items == 0 {
			return nil, nil
		}
		if l.Style == "page" {
			q.Set(l.Param, strconv.Itoa(c.pageNumber(pages)))
		} else {
			q.Set(l.Param, strconv.Itoa(total))
		}
	case "cursor":
		raw, _ := lookup(body, l.NextCursor)
		cursor, _ := scalar(raw)
		if cursor == "" {
			return nil, nil
		}
		q.Set(l.Param, cursor)
	case "link":
		m := linkNextRel.FindStringSubmatch(strings.Join(h.Values("Link"), ", "))
		if m == nil {
			return nil, nil
		}
		ref, err := cur.Parse(m[1])
		if err != nil {
			return nil, err
		}
		if ref.Host != cur.Host || ref.Scheme != cur.Scheme {
			return nil, fmt.Errorf("next link leaves the host: %s", ref.Host)
		}
		return ref, nil
	}
	u.RawQuery = q.Encode()
	return &u, nil
}

// walk reads every page. after runs once each page is received, before the next one is requested,
// and tells whether it changed the collection. The walk stops with errLoop when, without any change
// in between, a URL repeats or the same non-empty page is served three times.
// The pages read so far are returned even on error.
func (c *Client) walk(ctx context.Context, after func(pages [][]string) (bool, error)) ([][]string, error) {
	var pages [][]string
	total := 0
	visited, served := map[string]bool{}, map[string]int{}
	u, err := c.firstURL()
	for u != nil && err == nil {
		if visited[u.String()] {
			return pages, errLoop
		}
		visited[u.String()] = true
		var body any
		var h http.Header
		if body, h, err = c.do(ctx, http.MethodGet, u.String(), nil); err != nil {
			break
		}
		raw, _ := lookup(body, c.cfg.List.Items)
		items, ok := raw.([]any)
		if !ok {
			return pages, fmt.Errorf("list: no array at %q", c.cfg.List.Items)
		}
		ids := make([]string, 0, len(items))
		for _, it := range items {
			v, _ := lookup(it, c.cfg.List.ID)
			id, ok := scalar(v)
			if !ok {
				return pages, fmt.Errorf("list: item without id at %q", c.cfg.List.ID)
			}
			ids = append(ids, id)
		}
		pages = append(pages, ids)
		total += len(ids)
		key := strings.Join(ids, "\x00")
		if served[key]++; len(ids) > 0 && served[key] >= 3 {
			return pages, errLoop
		}
		if u, err = c.next(u, body, h, len(pages), len(ids), total); err == nil && u != nil && after != nil {
			var changed bool
			if changed, err = after(pages); changed {
				clear(visited)
				clear(served)
			}
		}
	}
	return pages, err
}
