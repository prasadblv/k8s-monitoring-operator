package main

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
)

// defectRecord is one normalised defect/issue used by the release readiness
// open P0/P1 check.
type defectRecord struct {
	ID       string `json:"id"`
	Priority string `json:"priority"`
	Status   string `json:"status"`
	Title    string `json:"title,omitempty"`
}

type defectsDoc struct {
	CollectedAt string         `json:"collectedAt,omitempty"`
	Source      string         `json:"source,omitempty"`
	Defects     []defectRecord `json:"defects"`
}

var priorityLabelRe = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])p([0-9])(?:$|[^a-z0-9])`)

func normalisePriority(raw string) string {
	raw = strings.TrimSpace(strings.ToUpper(raw))
	if raw == "" {
		return ""
	}
	if len(raw) == 2 && raw[0] == 'P' && raw[1] >= '0' && raw[1] <= '9' {
		return raw
	}
	if m := priorityLabelRe.FindStringSubmatch(strings.ReplaceAll(strings.ReplaceAll(raw, "/", " "), ":", " ")); len(m) == 2 {
		return "P" + m[1]
	}
	return raw
}

func priorityFromLabels(labels []string) string {
	for _, l := range labels {
		l = strings.ToLower(strings.TrimSpace(l))
		if p := normalisePriority(l); len(p) == 2 && p[0] == 'P' {
			return p
		}
		for _, prefix := range []string{"priority/", "priority:", "priority-", "priority_", "severity/", "severity:", "sev-", "prio/", "prio-", "prio_"} {
			if strings.HasPrefix(l, prefix) {
				if p := normalisePriority(strings.TrimPrefix(l, prefix)); len(p) == 2 && p[0] == 'P' {
					return p
				}
			}
		}
	}
	return ""
}

func labelStrings(raw json.RawMessage) []string {
	var objs []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &objs); err == nil && len(objs) > 0 {
		var out []string
		for _, o := range objs {
			if o.Name != "" {
				out = append(out, o.Name)
			}
		}
		return out
	}
	var strs []string
	if err := json.Unmarshal(raw, &strs); err == nil {
		return strs
	}
	return nil
}

// parseDefectsInput normalises either a defects document
// ({"defects":[{id,priority,status,title}]}) or an issue-tracker export array
// (Gitea/GitHub shape with state + labels, or a {"items":[...]} search result).
func parseDefectsInput(raw []byte, now time.Time, source string) (defectsDoc, error) {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err == nil {
		if dRaw, ok := probe["defects"]; ok {
			var list []struct {
				ID       json.RawMessage `json:"id"`
				Priority string          `json:"priority"`
				Status   string          `json:"status"`
				Title    string          `json:"title"`
			}
			if err := json.Unmarshal(dRaw, &list); err != nil {
				return defectsDoc{}, fmt.Errorf("parse defects: %w", err)
			}
			doc := defectsDoc{CollectedAt: now.UTC().Format(time.RFC3339), Source: source, Defects: []defectRecord{}}
			for _, d := range list {
				id := strings.Trim(strings.TrimSpace(string(d.ID)), `"`)
				status := strings.ToLower(strings.TrimSpace(d.Status))
				if status == "" {
					status = "open"
				}
				doc.Defects = append(doc.Defects, defectRecord{
					ID:       id,
					Priority: normalisePriority(d.Priority),
					Status:   status,
					Title:    d.Title,
				})
			}
			return doc, nil
		}
		if issueRaw, ok := probe["items"]; ok {
			return parseIssueList(issueRaw, now, source)
		}
	}
	var arr json.RawMessage = raw
	if len(strings.TrimSpace(string(raw))) > 0 && strings.TrimSpace(string(raw))[0] == '[' {
		return parseIssueList(arr, now, source)
	}
	return defectsDoc{}, fmt.Errorf("unrecognised defects input: expected a defects document or issue array")
}

func parseIssueList(raw []byte, now time.Time, source string) (defectsDoc, error) {
	var issues []struct {
		Number json.RawMessage `json:"number"`
		ID     json.RawMessage `json:"id"`
		Title  string          `json:"title"`
		State  string          `json:"state"`
		Labels json.RawMessage `json:"labels"`
		// Gitea issues use a boolean "is_closed" / state values open|closed.
		Closed bool `json:"is_closed"`
	}
	if err := json.Unmarshal(raw, &issues); err != nil {
		return defectsDoc{}, fmt.Errorf("parse issue export: %w", err)
	}
	doc := defectsDoc{CollectedAt: now.UTC().Format(time.RFC3339), Source: source, Defects: []defectRecord{}}
	for _, is := range issues {
		id := strings.Trim(strings.TrimSpace(string(is.Number)), `"`)
		if id == "" {
			id = strings.Trim(strings.TrimSpace(string(is.ID)), `"`)
		}
		status := "open"
		state := strings.ToLower(strings.TrimSpace(is.State))
		if is.Closed || state == "closed" || state == "resolved" {
			status = "closed"
		}
		priority := priorityFromLabels(labelStrings(is.Labels))
		doc.Defects = append(doc.Defects, defectRecord{
			ID:       id,
			Priority: priority,
			Status:   status,
			Title:    is.Title,
		})
	}
	return doc, nil
}

func cmdDefects(args []string) error {
	if len(args) < 1 || args[0] != "collect" {
		return fmt.Errorf("usage: distctl defects collect --input <export.json> --out <defects.json>")
	}
	fs := newFlagSet("defects collect")
	input := fs.String("input", "", "exported issue/defect JSON")
	out := fs.String("out", "", "normalised defects output")
	source := fs.String("source", "", "source label")
	nowStr := fs.String("now", "", "collection time RFC3339")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *input == "" || *out == "" {
		return fmt.Errorf("--input and --out are required")
	}
	now, err := parseNow(*nowStr)
	if err != nil {
		return err
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	raw, err := os.ReadFile(*input)
	if err != nil {
		return fmt.Errorf("read defects input: %w", err)
	}
	doc, err := parseDefectsInput(raw, now, *source)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFile(*out, append(data, '\n')); err != nil {
		return err
	}
	openP0P1 := 0
	for _, d := range doc.Defects {
		if d.Status != "closed" && (d.Priority == "P0" || d.Priority == "P1") {
			openP0P1++
		}
	}
	fmt.Printf("collected %d defect(s) (%d open P0/P1) -> %s\n", len(doc.Defects), openP0P1, *out)
	return nil
}
