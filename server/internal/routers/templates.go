package routers

// Router setup templates (scripts ISPs paste, and the hotspot sign-in page) with {{placeholders}}. Syltech fills
// the placeholders per router; platform staff can change the rest. A template can't be saved without its required
// placeholders or with unknown ones, and values are replaced literally (no template language).

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

const TemplateMaxLength = 20_000

// TemplateSpec is one editable template.
type TemplateSpec struct {
	Key, Title, Help, Default string
	Placeholders              [][2]string // name, what it is (in the order shown)
	Required                  []string
}

// Spec: the template with this key, or nil.
func Spec(key string) *TemplateSpec {
	for i := range Templates {
		if Templates[i].Key == key {
			return &Templates[i]
		}
	}
	return nil
}

// Validate says what's wrong with a template body ("" if nothing).
func (t *TemplateSpec) Validate(body string) string {
	if strings.TrimSpace(body) == "" {
		return "The template is empty."
	}
	if n := len([]rune(body)); n > TemplateMaxLength {
		return "The template is longer than 20,000 characters."
	}
	used := map[string]bool{}
	for _, m := range placeholder.FindAllStringSubmatch(body, -1) {
		used[m[1]] = true
	}
	known := map[string]bool{}
	for _, p := range t.Placeholders {
		known[p[0]] = true
	}
	var unknown []string
	for name := range used {
		if !known[name] {
			unknown = append(unknown, "{{"+name+"}}")
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return "Unknown placeholder(s): " + strings.Join(unknown, ", ") + "."
	}
	var missing []string
	for _, r := range t.Required {
		if !used[r] {
			missing = append(missing, "{{"+r+"}}")
		}
	}
	if len(missing) > 0 {
		return "Missing required placeholder(s): " + strings.Join(missing, ", ") + ". Without them the router can't connect."
	}
	return ""
}

// Preview fills a template with sample values (never real keys or passwords).
func Preview(body string) (string, error) { return fill(body, previewValues) }

var templateBodies = struct {
	sync.Mutex
	m map[string]cachedBody
}{m: map[string]cachedBody{}}

type cachedBody struct {
	body string
	at   time.Time
}

// TemplateBody is the template in use (saved, or the default), cached for a minute and dropped on save.
func TemplateBody(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, key string) (string, error) {
	spec := Spec(key)
	if spec == nil {
		return "", fmt.Errorf("no template %q", key)
	}
	templateBodies.Lock()
	c, ok := templateBodies.m[key]
	templateBodies.Unlock()
	if ok && time.Since(c.at) < time.Minute {
		return c.body, nil
	}
	var body string
	err := q.QueryRow(ctx, `SELECT body FROM routers_setuptemplate WHERE key = $1`, key).Scan(&body)
	if errors.Is(err, pgx.ErrNoRows) {
		body, err = spec.Default, nil
	}
	if err != nil {
		return "", err
	}
	templateBodies.Lock()
	templateBodies.m[key] = cachedBody{body, time.Now()}
	templateBodies.Unlock()
	return body, nil
}

// ForgetTemplate: the next script anywhere uses the template just saved.
func ForgetTemplate(key string) {
	templateBodies.Lock()
	delete(templateBodies.m, key)
	templateBodies.Unlock()
}

// Render fills the template in use.
func Render(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, key string, values map[string]string) (string, error) {
	body, err := TemplateBody(ctx, q, key)
	if err != nil {
		return "", err
	}
	return fill(body, values)
}
