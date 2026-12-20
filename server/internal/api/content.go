package api

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// The public site's content (FAQs, guides, the privacy notice and terms) and its editor in Platform → Site content,
// with the provider search and sign-up switches. Public reads are kept as ready JSON in memory (the landing page
// is the most visited page) and dropped the moment an editor saves: pg_notify('syld_forget', 'site') in the
// saving transaction reaches every syld.

func (s *Server) contentRoutes() {
	s.handle("GET /site/faqs", public, s.siteFaqs)
	s.handle("GET /site/posts", public, s.sitePosts)
	s.handle("GET /site/posts/{slug}", public, s.sitePost)
	s.handle("GET /site/signup", public, s.signupOpen)
	s.handle("GET /site/legal", public, s.siteLegal)
	s.handle("GET /site/legal/{kind}", public, s.siteLegalPage)

	s.handle("GET /platform/content/faqs", platAuth, s.adminFaqs)
	s.handle("POST /platform/content/faqs", platAuth, s.createFaq)
	s.handle("PUT /platform/content/faqs/{id}", platAuth, s.updateFaq)
	s.handle("DELETE /platform/content/faqs/{id}", platAuth, s.deleteFaq)
	s.handle("GET /platform/content/posts", platAuth, s.adminPosts)
	s.handle("POST /platform/content/posts", platAuth, s.createPost)
	s.handle("GET /platform/content/posts/{id}", platAuth, s.adminPost)
	s.handle("PUT /platform/content/posts/{id}", platAuth, s.updatePost)
	s.handle("DELETE /platform/content/posts/{id}", platAuth, s.deletePost)
	s.handle("GET /platform/content/directory", platAuth, s.getDirectory)
	s.handle("PUT /platform/content/directory", platAuth, s.putDirectory)
	s.handle("GET /platform/content/legal", platAuth, s.adminLegal)
	s.handle("PUT /platform/content/legal/{kind}", platAuth, s.saveLegal)
}

// ---- public, from memory ----------------------------------------------------------------------------------------

var sitePages = newCache[[]byte](1000) // "faqs", "posts", "post:<slug>", "legal", "legal:<kind>"

// publicJSON: the same for everyone; browsers and Caddy may keep it a minute.
type publicJSON []byte

func (s *Server) cachedSite(ctx context.Context, key string, build func(context.Context) (any, error)) (any, error) {
	if b, ok := sitePages.get(key); ok {
		return publicJSON(b), nil
	}
	v, err := build(ctx)
	if err != nil || v == nil {
		return nil, err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	sitePages.set(key, b, 5*time.Minute)
	return publicJSON(b), nil
}

// forgetSite drops the public copies when the saving transaction commits (every syld hears it).
func forgetSite(ctx context.Context, q execer) error {
	_, err := q.Exec(ctx, `SELECT pg_notify('syld_forget', 'site')`)
	return err
}

type faqOut struct {
	ID          int64  `json:"id"`
	Question    string `json:"question"`
	Answer      string `json:"answer"`
	Audience    string `json:"audience"`
	Position    int    `json:"position"`
	IsPublished bool   `json:"is_published"`
	UpdatedAt   *Time  `json:"updated_at,omitempty"` // the editor's copy only
}

func (s *Server) faqs(ctx context.Context, published bool, limit int) ([]faqOut, error) {
	rows, err := s.DB.Query(ctx, `SELECT id, question, answer, audience, position, is_published, updated_at FROM content_faq
		WHERE is_published OR NOT $1 ORDER BY position, id LIMIT $2`, published, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []faqOut{}
	for rows.Next() {
		var f faqOut
		var at time.Time
		if err := rows.Scan(&f.ID, &f.Question, &f.Answer, &f.Audience, &f.Position, &f.IsPublished, &at); err != nil {
			return nil, err
		}
		if !published {
			f.UpdatedAt = timePtr(&at)
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Server) siteFaqs(r *Request) (int, any, error) {
	v, err := s.cachedSite(r.Context(), "faqs", func(ctx context.Context) (any, error) { return s.faqs(ctx, true, 200) })
	return 200, v, err
}

type postCard struct {
	Slug           string   `json:"slug"`
	Title          string   `json:"title"`
	Summary        string   `json:"summary"`
	Category       string   `json:"category"`
	Tags           []string `json:"tags"`
	ReadingMinutes int      `json:"reading_minutes"`
	PublishedAt    *string  `json:"published_at"`
}

func tagList(tags string) []string {
	out := []string{}
	for _, t := range strings.Split(tags, ",") {
		if t = strings.TrimSpace(t); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func card(slug, title, summary, category, tags string, minutes int, published *time.Time) postCard {
	c := postCard{Slug: slug, Title: title, Summary: summary, Category: category, Tags: tagList(tags), ReadingMinutes: minutes}
	if published != nil {
		iso := pyISO(*published)
		c.PublishedAt = &iso
	}
	return c
}

func (s *Server) sitePosts(r *Request) (int, any, error) {
	v, err := s.cachedSite(r.Context(), "posts", func(ctx context.Context) (any, error) {
		rows, err := s.DB.Query(ctx, `SELECT slug, title, summary, category, tags, reading_minutes, published_at FROM content_post
			WHERE is_published ORDER BY published_at DESC, created_at DESC LIMIT 200`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := []postCard{}
		for rows.Next() {
			var slug, title, summary, category, tags string
			var minutes int
			var at *time.Time
			if err := rows.Scan(&slug, &title, &summary, &category, &tags, &minutes, &at); err != nil {
				return nil, err
			}
			out = append(out, card(slug, title, summary, category, tags, minutes, at))
		}
		return out, rows.Err()
	})
	return 200, v, err
}

func (s *Server) sitePost(r *Request) (int, any, error) {
	slug := r.PathValue("slug")
	v, err := s.cachedSite(r.Context(), "post:"+slug, func(ctx context.Context) (any, error) {
		var title, summary, category, tags, body, author string
		var minutes int
		var at *time.Time
		err := s.DB.QueryRow(ctx, `SELECT p.title, p.summary, p.category, p.tags, p.reading_minutes, p.published_at, p.body,
				COALESCE(u.full_name, 'Syltech')
			FROM content_post p LEFT JOIN accounts_user u ON u.id = p.author_id WHERE p.slug = $1 AND p.is_published`, slug).
			Scan(&title, &summary, &category, &tags, &minutes, &at, &body, &author)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return struct {
			postCard
			Body   string `json:"body"`
			Author string `json:"author"`
		}{card(slug, title, summary, category, tags, minutes, at), body, author}, nil
	})
	if err == nil && v == nil {
		err = notFound("Guide not found.")
	}
	return 200, v, err
}

// directoryRow makes Platform → Site content's single settings row on first use.
func (s *Server) directoryRow(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, lock bool) (map[string]any, error) {
	query := `INSERT INTO content_directory (id, show_unhealthy, list_without_payments, open_signup, trial_minutes, updated_at)
		VALUES (1, false, false, true, 7200, now()) ON CONFLICT (id) DO UPDATE SET id = 1
		RETURNING show_unhealthy, list_without_payments, open_signup, trial_minutes`
	if !lock { // reading: an existing row isn't touched
		var a, b, c bool
		var m int
		err := q.QueryRow(ctx, `SELECT show_unhealthy, list_without_payments, open_signup, trial_minutes FROM content_directory WHERE id = 1`).
			Scan(&a, &b, &c, &m)
		if err == nil {
			return map[string]any{"show_unhealthy": a, "list_without_payments": b, "open_signup": c, "trial_minutes": m}, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
	}
	var a, b, c bool
	var m int
	if err := q.QueryRow(ctx, query).Scan(&a, &b, &c, &m); err != nil { // the upsert also locks the row
		return nil, err
	}
	return map[string]any{"show_unhealthy": a, "list_without_payments": b, "open_signup": c, "trial_minutes": m}, nil
}

func (s *Server) signupOpen(r *Request) (int, any, error) {
	d, err := s.directoryRow(r.Context(), s.DB, false)
	if err != nil {
		return 0, nil, err
	}
	return 200, map[string]any{"open": d["open_signup"], "trial_minutes": d["trial_minutes"]}, nil
}

var legalKinds = set("privacy", "terms")

func (s *Server) siteLegal(r *Request) (int, any, error) {
	v, err := s.cachedSite(r.Context(), "legal", func(ctx context.Context) (any, error) {
		rows, err := s.DB.Query(ctx, `SELECT kind, title FROM content_legalpage WHERE is_published ORDER BY kind`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := []map[string]string{}
		for rows.Next() {
			var k, t string
			if err := rows.Scan(&k, &t); err != nil {
				return nil, err
			}
			out = append(out, map[string]string{"kind": k, "title": t})
		}
		return out, rows.Err()
	})
	return 200, v, err
}

func (s *Server) siteLegalPage(r *Request) (int, any, error) {
	kind := r.PathValue("kind")
	if !legalKinds[kind] {
		return 0, nil, notFound("No such page.")
	}
	v, err := s.cachedSite(r.Context(), "legal:"+kind, func(ctx context.Context) (any, error) {
		var title, body string
		var version int
		var at time.Time
		err := s.DB.QueryRow(ctx, `SELECT title, body, version, updated_at FROM content_legalpage WHERE kind = $1 AND is_published`, kind).
			Scan(&title, &body, &version, &at)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return map[string]any{"kind": kind, "title": title, "body": body, "version": version, "updated_at": pyISO(at)}, nil
	})
	if err == nil && v == nil {
		err = notFound("Not published yet.")
	}
	return 200, v, err
}

// ---- reading an editor's form the way pydantic does -------------------------------------------------------------

type form struct {
	raw    map[string]json.RawMessage
	errors map[string]string
}

func (r *Request) form(limit int64) (*form, error) {
	f := &form{errors: map[string]string{}}
	if err := r.decodeUpTo(&f.raw, limit); err != nil {
		return nil, err
	}
	if f.raw == nil {
		f.raw = map[string]json.RawMessage{}
	}
	return f, nil
}

func (f *form) value(k string) (json.RawMessage, bool) {
	v, ok := f.raw[k]
	return v, ok && !isNull(v)
}

// text: a string of min–max characters; def when absent (required when def is nil).
func (f *form) text(k string, min, max int, def *string) string {
	v, ok := f.raw[k]
	if !ok {
		if def == nil {
			f.errors[k] = "Field required"
			return ""
		}
		return *def
	}
	var x string
	if json.Unmarshal(v, &x) != nil || isNull(v) {
		f.errors[k] = "Input should be a valid string"
		return ""
	}
	if e := required(k, x, min, max); e != nil {
		f.errors[k] = e.Details["fields"].(map[string]string)[k]
	}
	return x
}

func (f *form) flag(k string, def *bool) bool {
	v, ok := f.raw[k]
	if !ok {
		if def == nil {
			f.errors[k] = "Field required"
			return false
		}
		return *def
	}
	if b, ok := laxBool(v); ok {
		return b
	}
	f.errors[k] = "Input should be a valid boolean"
	return false
}

// laxBool reads a yes/no as pydantic does: true/false, 1/0, and words like "yes", "off", "t".
func laxBool(v json.RawMessage) (bool, bool) {
	var b bool
	if json.Unmarshal(v, &b) == nil && !isNull(v) {
		return b, true
	}
	var n float64
	if json.Unmarshal(v, &n) == nil && !isNull(v) && (n == 0 || n == 1) {
		return n == 1, true
	}
	var w string
	if json.Unmarshal(v, &w) == nil {
		switch strings.ToLower(w) {
		case "1", "on", "t", "true", "y", "yes":
			return true, true
		case "0", "off", "f", "false", "n", "no":
			return false, true
		}
	}
	return false, false
}

func (f *form) number(k string, lo, hi, def int) int {
	v, ok := f.raw[k]
	if !ok {
		return def
	}
	var n float64
	if json.Unmarshal(v, &n) != nil || isNull(v) || n != math.Trunc(n) {
		f.errors[k] = "Input should be a valid integer"
		return 0
	}
	switch {
	case n < float64(lo):
		f.errors[k] = "Input should be greater than or equal to " + strconv.Itoa(lo)
	case n > float64(hi):
		f.errors[k] = "Input should be less than or equal to " + strconv.Itoa(hi)
	}
	return int(n)
}

func (f *form) choice(k string, def string, ok []string) string {
	v, present := f.raw[k]
	if !present {
		return def
	}
	var c string
	if json.Unmarshal(v, &c) == nil && contains(ok, c) {
		return c
	}
	f.errors[k] = "Input should be " + quoteList(ok)
	return ""
}

func (f *form) done(order ...string) error {
	if len(f.errors) == 0 {
		return nil
	}
	return fieldErrors(f.errors, order...)
}

func ptr[T any](v T) *T { return &v }

func pathID(r *Request, field string) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return 0, invalid("path."+field, "Input should be a valid integer, unable to parse string as an integer")
	}
	return id, nil
}

// ---- FAQs -------------------------------------------------------------------------------------------------------

func (s *Server) adminFaqs(r *Request) (int, any, error) {
	out, err := s.faqs(r.Context(), false, 500)
	return 200, out, err
}

type faqIn struct {
	question, answer, audience string
	position                   int
	published                  bool
}

func (r *Request) faqForm() (*faqIn, error) {
	f, err := r.form(64 << 10)
	if err != nil {
		return nil, err
	}
	in := &faqIn{question: f.text("question", 5, 200, nil), answer: f.text("answer", 2, 5000, nil),
		audience: f.choice("audience", "isp", []string{"isp", "customer", "both"}), position: f.number("position", 0, 10000, 0),
		published: f.flag("is_published", ptr(true))}
	return in, f.done("question", "answer", "audience", "position", "is_published")
}

const faqCols = `id, question, answer, audience, position, is_published, updated_at`

func scanFaq(row pgx.Row) (*faqOut, error) {
	var f faqOut
	var at time.Time
	if err := row.Scan(&f.ID, &f.Question, &f.Answer, &f.Audience, &f.Position, &f.IsPublished, &at); err != nil {
		return nil, err
	}
	f.UpdatedAt = timePtr(&at)
	return &f, nil
}

// contentLog: the audit record and the public copies dropped, in the saving transaction.
func (s *Server) contentLog(r *Request, tx pgx.Tx, action, targetType, id, label, title string) error {
	if err := s.auditIn(r, tx, action, nil, targetType, id, label, map[string]any{"title": cut(title, 120)}); err != nil {
		return err
	}
	return forgetSite(r.Context(), tx)
}

func (s *Server) createFaq(r *Request) (int, any, error) {
	in, err := r.faqForm()
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	var out *faqOut
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var err error
		out, err = scanFaq(tx.QueryRow(ctx, `INSERT INTO content_faq (created_at, updated_at, question, answer, audience, position, is_published)
			VALUES (now(), now(), $1, $2, $3, $4, $5) RETURNING `+faqCols, in.question, in.answer, in.audience, in.position, in.published))
		if err != nil {
			return err
		}
		return s.contentLog(r, tx, "content.faq_created", "Faq", strconv.FormatInt(out.ID, 10), "", out.Question)
	})
	return 201, out, err
}

func (s *Server) updateFaq(r *Request) (int, any, error) {
	id, err := pathID(r, "faq_id")
	if err != nil {
		return 0, nil, err
	}
	in, err := r.faqForm()
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	var out *faqOut
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var err error
		out, err = scanFaq(tx.QueryRow(ctx, `UPDATE content_faq SET question = $2, answer = $3, audience = $4, position = $5,
			is_published = $6, updated_at = now() WHERE id = $1 RETURNING `+faqCols, id, in.question, in.answer, in.audience, in.position, in.published))
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("FAQ not found.")
		}
		if err != nil {
			return err
		}
		return s.contentLog(r, tx, "content.faq_updated", "Faq", strconv.FormatInt(id, 10), "", out.Question)
	})
	return 200, out, err
}

func (s *Server) deleteFaq(r *Request) (int, any, error) {
	id, err := pathID(r, "faq_id")
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var question string
		err := tx.QueryRow(ctx, `DELETE FROM content_faq WHERE id = $1 RETURNING question`, id).Scan(&question)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // already gone: nothing to do
		}
		if err != nil {
			return err
		}
		return s.contentLog(r, tx, "content.faq_deleted", "Faq", strconv.FormatInt(id, 10), "", question)
	})
	return 204, nil, err
}

// ---- guides -----------------------------------------------------------------------------------------------------

type postOut struct {
	ID             int64  `json:"id"`
	Slug           string `json:"slug"`
	Title          string `json:"title"`
	Summary        string `json:"summary"`
	Body           string `json:"body"`
	Category       string `json:"category"`
	Tags           string `json:"tags"`
	IsPublished    bool   `json:"is_published"`
	PublishedAt    *Time  `json:"published_at"`
	ReadingMinutes int    `json:"reading_minutes"`
	UpdatedAt      Time   `json:"updated_at"`
}

const postCols = `id, slug, title, summary, body, category, tags, is_published, published_at, reading_minutes, updated_at`

func scanPost(row pgx.Row) (*postOut, error) {
	var p postOut
	var pub *time.Time
	var at time.Time
	if err := row.Scan(&p.ID, &p.Slug, &p.Title, &p.Summary, &p.Body, &p.Category, &p.Tags, &p.IsPublished, &pub, &p.ReadingMinutes, &at); err != nil {
		return nil, err
	}
	p.PublishedAt, p.UpdatedAt = timePtr(pub), Time(at)
	return &p, nil
}

func (s *Server) adminPosts(r *Request) (int, any, error) {
	rows, err := s.DB.Query(r.Context(), `SELECT `+postCols+` FROM content_post ORDER BY published_at DESC, created_at DESC LIMIT 500`)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	out := []postOut{}
	for rows.Next() {
		p, err := scanPost(rows)
		if err != nil {
			return 0, nil, err
		}
		out = append(out, *p)
	}
	return 200, out, rows.Err()
}

func (s *Server) adminPost(r *Request) (int, any, error) {
	id, err := pathID(r, "post_id")
	if err != nil {
		return 0, nil, err
	}
	p, err := scanPost(s.DB.QueryRow(r.Context(), `SELECT `+postCols+` FROM content_post WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, notFound("Guide not found.")
	}
	return 200, p, err
}

var slugChars = regexp.MustCompile(`^[a-z0-9-]*$`)

type postIn struct {
	title, slug, summary, body, category, tags string
	published                                  bool
	minutes                                    int
}

func (r *Request) postForm() (*postIn, error) {
	f, err := r.form(1 << 20) // a guide is up to 100 000 characters
	if err != nil {
		return nil, err
	}
	in := &postIn{title: f.text("title", 5, 160, nil), slug: f.text("slug", 0, 120, ptr("")), summary: f.text("summary", 10, 300, nil),
		body: f.text("body", 10, 100000, nil), category: f.choice("category", "setup", []string{"setup", "gotcha", "howto", "news"}),
		tags: f.text("tags", 0, 200, ptr("")), published: f.flag("is_published", ptr(false))}
	if _, bad := f.errors["slug"]; !bad && !slugChars.MatchString(in.slug) {
		f.errors["slug"] = "String should match pattern '^[a-z0-9-]*$'"
	}
	if err := f.done("title", "slug", "summary", "body", "category", "tags", "is_published"); err != nil {
		return nil, err
	}
	if in.slug == "" {
		in.slug = cut(slugify(in.title), 120)
	}
	in.minutes = max(1, int(math.Ceil(float64(len(strings.Fields(in.body)))/220)))
	return in, nil
}

func slugTaken() *Error {
	return conflict("slug_taken", "Another guide already uses this web address (slug).").With(map[string]any{"field": "slug"})
}

func (s *Server) savePost(r *Request, id *int64) (*postOut, error) {
	in, err := r.postForm()
	if err != nil {
		return nil, err
	}
	ctx := r.Context()
	var out *postOut
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var err error
		if id == nil {
			out, err = scanPost(tx.QueryRow(ctx, `INSERT INTO content_post (created_at, updated_at, slug, title, summary, body, category, tags,
					is_published, published_at, author_id, reading_minutes)
				VALUES (now(), now(), $1, $2, $3, $4, $5, $6, $7, CASE WHEN $7 THEN now() END, $8, $9) RETURNING `+postCols,
				in.slug, in.title, in.summary, in.body, in.category, in.tags, in.published, r.User.ID, in.minutes))
		} else { // published_at is set the first time it's published and kept; the first editor stays the author
			out, err = scanPost(tx.QueryRow(ctx, `UPDATE content_post SET slug = $2, title = $3, summary = $4, body = $5, category = $6,
					tags = $7, is_published = $8, published_at = CASE WHEN $8 AND published_at IS NULL THEN now() ELSE published_at END,
					author_id = COALESCE(author_id, $9), reading_minutes = $10, updated_at = now()
				WHERE id = $1 RETURNING `+postCols,
				*id, in.slug, in.title, in.summary, in.body, in.category, in.tags, in.published, r.User.ID, in.minutes))
			if errors.Is(err, pgx.ErrNoRows) {
				return notFound("Guide not found.")
			}
		}
		if isUniqueViolation(err) {
			return slugTaken()
		}
		if err != nil {
			return err
		}
		return s.contentLog(r, tx, "content.post_saved", "Post", strconv.FormatInt(out.ID, 10), out.Title, out.Title)
	})
	return out, err
}

func (s *Server) createPost(r *Request) (int, any, error) {
	out, err := s.savePost(r, nil)
	return 201, out, err
}

func (s *Server) updatePost(r *Request) (int, any, error) {
	id, err := pathID(r, "post_id")
	if err != nil {
		return 0, nil, err
	}
	out, err := s.savePost(r, &id) // the form is checked first, then the guide looked up (as Django)
	return 200, out, err
}

func (s *Server) deletePost(r *Request) (int, any, error) {
	id, err := pathID(r, "post_id")
	if err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var title string
		err := tx.QueryRow(ctx, `DELETE FROM content_post WHERE id = $1 RETURNING title`, id).Scan(&title)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return s.contentLog(r, tx, "content.post_deleted", "Post", strconv.FormatInt(id, 10), title, title)
	})
	return 204, nil, err
}

// ---- provider search, sign-up and the free trial ------------------------------------------------------------------

func (s *Server) getDirectory(r *Request) (int, any, error) {
	d, err := s.directoryRow(r.Context(), s.DB, false)
	return 200, d, err
}

// putDirectory: only the fields sent change. Who is listed changing drops the map and directory answers.
func (s *Server) putDirectory(r *Request) (int, any, error) {
	f, err := r.form(64 << 10)
	if err != nil {
		return 0, nil, err
	}
	sent := map[string]any{}
	for _, k := range []string{"show_unhealthy", "list_without_payments", "open_signup"} {
		if _, ok := f.value(k); ok {
			sent[k] = f.flag(k, nil)
		}
	}
	if _, ok := f.value("trial_minutes"); ok {
		sent["trial_minutes"] = f.number("trial_minutes", 0, 365*24*60, 0)
	}
	if err := f.done("show_unhealthy", "list_without_payments", "open_signup", "trial_minutes"); err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	var out map[string]any
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		d, err := s.directoryRow(ctx, tx, true)
		if err != nil {
			return err
		}
		changed := map[string]any{}
		for k, v := range sent {
			if d[k] != v {
				changed[k], d[k] = v, v
			}
		}
		out = d
		if len(changed) == 0 {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE content_directory SET show_unhealthy = $1, list_without_payments = $2, open_signup = $3,
			trial_minutes = $4, updated_at = now() WHERE id = 1`, d["show_unhealthy"], d["list_without_payments"], d["open_signup"],
			d["trial_minutes"]); err != nil {
			return err
		}
		if err := s.auditIn(r, tx, "content.directory_changed", nil, "", "", "", changed); err != nil {
			return err
		}
		if _, trialOnly := changed["trial_minutes"]; trialOnly && len(changed) == 1 {
			return nil
		}
		_, err = tx.Exec(ctx, `SELECT pg_notify('syld_forget', 'directory')`)
		return err
	})
	return 200, out, err
}

// ---- legal pages ----------------------------------------------------------------------------------------------------

type legalOut struct {
	Kind        string `json:"kind"`
	Title       string `json:"title"`
	Body        string `json:"body"`
	IsPublished bool   `json:"is_published"`
	Version     int    `json:"version"`
	UpdatedAt   Time   `json:"updated_at"`
	UpdatedBy   string `json:"updated_by"`
}

const legalCols = `p.kind, p.title, p.body, p.is_published, p.version, p.updated_at, COALESCE(NULLIF(u.full_name, ''), u.email, '')`

func scanLegal(row pgx.Row) (*legalOut, error) {
	var l legalOut
	var at time.Time
	if err := row.Scan(&l.Kind, &l.Title, &l.Body, &l.IsPublished, &l.Version, &at, &l.UpdatedBy); err != nil {
		return nil, err
	}
	l.UpdatedAt = Time(at)
	return &l, nil
}

func (s *Server) adminLegal(r *Request) (int, any, error) {
	rows, err := s.DB.Query(r.Context(), `SELECT `+legalCols+` FROM content_legalpage p LEFT JOIN accounts_user u ON u.id = p.updated_by_id
		ORDER BY p.kind`)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	out := []legalOut{}
	for rows.Next() {
		l, err := scanLegal(rows)
		if err != nil {
			return 0, nil, err
		}
		out = append(out, *l)
	}
	return 200, out, rows.Err()
}

// saveLegal: a published change goes up a version; saving the same text again changes nothing.
func (s *Server) saveLegal(r *Request) (int, any, error) {
	kind := r.PathValue("kind")
	f, err := r.form(512 << 10)
	if err != nil {
		return 0, nil, err
	}
	title, body, published := f.text("title", 2, 120, nil), f.text("body", 0, 60000, nil), f.flag("is_published", nil)
	if err := f.done("title", "body", "is_published"); err != nil {
		return 0, nil, err
	}
	ctx := r.Context()
	var out *legalOut
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var oldTitle, oldBody string
		var was bool
		err := tx.QueryRow(ctx, `SELECT title, body, is_published FROM content_legalpage WHERE kind = $1 FOR UPDATE`, kind).
			Scan(&oldTitle, &oldBody, &was)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("No such page.")
		}
		if err != nil {
			return err
		}
		if published && strings.Contains(body, "[DRAFT") {
			return Fail(400, "draft_text", "Replace the draft outline (the parts in [brackets]) with your own wording before publishing.")
		}
		if oldTitle != title || oldBody != body || was != published {
			var version int
			if err := tx.QueryRow(ctx, `UPDATE content_legalpage SET title = $2, body = $3, is_published = $4,
					version = version + CASE WHEN $4 AND ($5 OR NOT $6) THEN 1 ELSE 0 END, updated_by_id = $7, updated_at = now()
				WHERE kind = $1 RETURNING version`, kind, title, body, published, oldBody != body, was, r.User.ID).Scan(&version); err != nil {
				return err
			}
			if err := s.auditIn(r, tx, "content.legal_saved", nil, "LegalPage", kind, title,
				map[string]any{"kind": kind, "published": published, "version": version}); err != nil {
				return err
			}
			if err := forgetSite(ctx, tx); err != nil {
				return err
			}
		}
		out, err = scanLegal(tx.QueryRow(ctx, `SELECT `+legalCols+` FROM content_legalpage p LEFT JOIN accounts_user u ON u.id = p.updated_by_id
			WHERE p.kind = $1`, kind))
		return err
	})
	return 200, out, err
}
