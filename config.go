package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
)

// Config describes how to talk to the API under test.
type Config struct {
	BaseURL string            `json:"base_url"`
	Headers map[string]string `json:"headers"`
	List    ListConfig        `json:"list"`
	Create  CreateConfig      `json:"create"`
	Delete  DeleteConfig      `json:"delete"`
	Update  UpdateConfig      `json:"update"`
	Seeds   int               `json:"seeds"`
}

// ListConfig describes the paginated endpoint.
type ListConfig struct {
	Path       string `json:"path"`
	Items      string `json:"items"` // dotted path to the array; empty means the body is the array
	ID         string `json:"id"`
	Style      string `json:"style"` // page, offset, cursor or link
	Param      string `json:"param"`
	LimitParam string `json:"limit_param"`
	Limit      int    `json:"limit"`
	FirstPage  *int   `json:"first_page"`
	NextCursor string `json:"next_cursor"`
}

// CreateConfig describes how to add one record. {{n}} in the body becomes a unique number.
type CreateConfig struct {
	Method string          `json:"method"`
	Path   string          `json:"path"`
	Body   json.RawMessage `json:"body"`
	ID     string          `json:"id"`
}

// DeleteConfig describes how to remove one record. {id} in the path is replaced.
type DeleteConfig struct {
	Method string `json:"method"`
	Path   string `json:"path"`
}

// UpdateConfig describes how to change one record. It is optional.
type UpdateConfig struct {
	Method string          `json:"method"`
	Path   string          `json:"path"`
	Body   json.RawMessage `json:"body"`
}

func loadConfig(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(strings.NewReader(os.ExpandEnv(string(raw))))
	dec.DisallowUnknownFields()
	var c Config
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &c, c.normalize()
}

func setDefault(s *string, v string) {
	if *s == "" {
		*s = v
	}
}

func (c *Config) normalize() error {
	u, err := url.Parse(c.BaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("base_url must be an absolute http(s) URL")
	}
	c.BaseURL = strings.TrimRight(c.BaseURL, "/")
	setDefault(&c.List.ID, "id")
	setDefault(&c.List.LimitParam, "limit")
	setDefault(&c.Create.Method, "POST")
	setDefault(&c.Create.ID, "id")
	setDefault(&c.Create.Path, c.List.Path)
	setDefault(&c.Delete.Method, "DELETE")
	setDefault(&c.Update.Method, "PATCH")
	switch c.List.Style {
	case "page", "offset", "cursor":
		setDefault(&c.List.Param, c.List.Style)
	case "link":
	default:
		return fmt.Errorf("list.style %q: want page, offset, cursor or link", c.List.Style)
	}
	if c.List.Style == "cursor" && c.List.NextCursor == "" {
		return errors.New("list.next_cursor is required for the cursor style")
	}
	if c.List.Limit == 0 {
		c.List.Limit = 3
	}
	if c.Seeds == 0 {
		c.Seeds = 3*c.List.Limit + 1
	}
	if c.List.Limit < 1 {
		return errors.New("list.limit must be positive")
	}
	return nil
}

// checkWritable validates what only the run command needs.
func (c *Config) checkWritable() error {
	if c.Seeds <= c.List.Limit {
		return errors.New("seeds must be greater than list.limit, otherwise there is only one page")
	}
	if !strings.Contains(c.Delete.Path, "{id}") {
		return errors.New("delete.path must contain {id}")
	}
	if c.Update.Path != "" && !strings.Contains(c.Update.Path, "{id}") {
		return errors.New("update.path must contain {id}")
	}
	return nil
}

func (c *Config) isLoopback() bool {
	u, err := url.Parse(c.BaseURL)
	if err != nil {
		return false
	}
	host := u.Hostname()
	ip := net.ParseIP(host)
	return host == "localhost" || (ip != nil && ip.IsLoopback())
}
