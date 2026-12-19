package api

// Vouchers (apps/subscribers/vouchers_api.py): printed batches to sell, single codes issued to one customer, and
// staff using a code for a customer.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/csv"
	"encoding/json"
	"errors"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"syltech/internal/billing"
	"syltech/internal/messages"
	"syltech/internal/payments"
)

const (
	voucherAlphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789" // no 0/O, 1/I/L: easy to read off a printed card
	voucherLength   = 8                                 // 31^8 ≈ 850 billion codes
	maxBatch        = 1000
)

var (
	makeRoles      = []string{"owner", "admin"}
	useRoles       = []string{"owner", "admin", "support"}
	purposeLabels  = map[string]string{"sale": "Cards to sell", "cash": "Paid in cash", "mpesa_issue": "M-Pesa problem", "goodwill": "Goodwill / compensation"}
	errVouchersOff = func() *Error {
		return Fail(400, "vouchers_disabled", "Vouchers are off for your business. Switch them on in Settings → General.")
	}
)

func vouchersOn(isp *ISP) bool {
	var addons map[string]any
	_ = json.Unmarshal(isp.Addons, &addons)
	return truthy(addons["vouchers"])
}

func (s *Server) voucherRoutes() {
	s.handle("GET /vouchers/batches", ispAuth, s.listBatches)
	s.handle("POST /vouchers/batches", ispAuth, s.makeBatch)
	s.handle("POST /vouchers/issue", ispAuth, s.issueVoucher)
	s.handle("GET /vouchers/batches/{id}/codes", ispAuth, s.batchCodes)
	s.handle("GET /vouchers/batches/{id}/codes.csv", ispAuth, s.batchCSV)
	s.handle("POST /vouchers/batches/{id}/void", ispAuth, s.voidBatch)
	s.handle("POST /vouchers/redeem", ispAuth, s.staffRedeem)
}

type batchOut struct {
	ID         string         `json:"id"`
	Name       string         `json:"name"`
	Purpose    string         `json:"purpose"`
	UnitPrice  *string        `json:"unit_price"`
	IssuedTo   string         `json:"issued_to"`
	Note       string         `json:"note"`
	Package    map[string]any `json:"package"`
	Count      int            `json:"count"`
	Used       int            `json:"used"`
	Unused     int            `json:"unused"`
	Void       int            `json:"void"`
	ValidUntil any            `json:"valid_until"`
	Created    Time           `json:"created_at"`
	CreatedBy  string         `json:"created_by"`

	validUntil *time.Time
	pkgName    string
	pkgPrice   string
}

// The counts come from the (batch, status) index: one small index scan per batch.
const batchSelect = `SELECT b.id::text, b.name, b.purpose, b.unit_price::text, b.issued_to, b.note, b.count, b.valid_until, b.created_at,
	COALESCE(NULLIF(u.full_name, ''), u.email, ''), p.id::text, p.name, p.kind, p.price::text,
	(SELECT count(*) FROM subscribers_voucher v WHERE v.batch_id = b.id AND v.status = 'used'),
	(SELECT count(*) FROM subscribers_voucher v WHERE v.batch_id = b.id AND v.status = 'unused'),
	(SELECT count(*) FROM subscribers_voucher v WHERE v.batch_id = b.id AND v.status = 'void')
	FROM subscribers_voucherbatch b JOIN packages_package p ON p.id = b.package_id LEFT JOIN accounts_user u ON u.id = b.created_by_id `

// batchWhere is SQL written in this file (typed constants), never text from a request.
type batchWhere string

const (
	batchesOf batchWhere = `WHERE b.isp_id = $1 ORDER BY b.created_at DESC LIMIT 200`
	batchByID batchWhere = `WHERE b.isp_id = $1 AND b.id = $2`
)

func (s *Server) batches(ctx context.Context, where batchWhere, args ...any) ([]*batchOut, error) {
	rows, err := s.DB.Query(ctx, batchSelect+string(where), args...)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*batchOut, error) {
		b := &batchOut{}
		var created time.Time
		var pid, kind string
		err := row.Scan(&b.ID, &b.Name, &b.Purpose, &b.UnitPrice, &b.IssuedTo, &b.Note, &b.Count, &b.validUntil, &created, &b.CreatedBy,
			&pid, &b.pkgName, &kind, &b.pkgPrice, &b.Used, &b.Unused, &b.Void)
		b.Created, b.ValidUntil = Time(created), optTime(b.validUntil)
		b.Package = map[string]any{"id": pid, "name": b.pkgName, "kind": kind, "price": b.pkgPrice}
		return b, err
	})
	if out == nil {
		out = []*batchOut{}
	}
	return out, err
}

func (s *Server) batchOf(ctx context.Context, isp, id string) (*batchOut, error) {
	if !isUUID(id) {
		return nil, invalid("path.batch_id", "Input should be a valid UUID")
	}
	list, err := s.batches(ctx, batchByID, isp, id)
	if err == nil && len(list) == 0 {
		return nil, notFound("Voucher batch not found.")
	}
	if err != nil {
		return nil, err
	}
	return list[0], nil
}

func (s *Server) listBatches(r *Request) (int, any, error) {
	t, err := s.tenant(r)
	if err != nil {
		return 0, nil, err
	}
	out, err := s.batches(r.Context(), batchesOf, t.ISP.ID)
	return 200, out, err
}

// voucherPackage: the package must be the ISP's own.
func (s *Server) voucherPackage(ctx context.Context, isp string, id *string) (*payments.Package, error) {
	if id == nil {
		return nil, invalid("package_id", "Field required")
	}
	if !isUUID(*id) {
		return nil, invalid("package_id", "Input should be a valid UUID")
	}
	p := &payments.Package{}
	var price string
	err := s.DB.QueryRow(ctx, `SELECT id::text, name, kind, validity_unit, validity_value, price::text FROM packages_package
		WHERE isp_id = $1 AND id = $2`, isp, *id).Scan(&p.ID, &p.Name, &p.Kind, &p.Unit, &p.Value, &price)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, Fail(400, "validation_error", "Choose one of your packages.").With(map[string]any{"field": "package_id"})
	}
	if err != nil {
		return nil, err
	}
	p.Price, err = billing.Cents(price)
	return p, err
}

func validUntil(raw *string) (*time.Time, error) {
	if raw == nil {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339Nano, *raw)
	if err != nil {
		if t, err = time.ParseInLocation("2006-01-02T15:04:05", *raw, time.UTC); err != nil {
			return nil, invalid("valid_until", "Input should be a valid datetime")
		}
	}
	if !t.After(time.Now()) {
		return nil, Fail(400, "validation_error", "The use-by time must be in the future.").With(map[string]any{"field": "valid_until"})
	}
	return &t, nil
}

type newBatch struct {
	pkg                   *payments.Package
	count                 int
	name, purpose, issued string
	note                  string
	unitPrice             *int64
	validUntil            *time.Time
}

// makeCodes draws codes and inserts them; the (isp, code) unique index turns away any that exist, and those are
// drawn again. One statement per round, almost always one round.
func makeCodes(ctx context.Context, q pgx.Tx, isp, batch, pkg string, count int) error {
	max := big.NewInt(int64(len(voucherAlphabet)))
	for made := 0; made < count; {
		codes := make([]string, 0, count-made)
		for range count - made {
			var b strings.Builder
			for range voucherLength {
				n, err := rand.Int(rand.Reader, max)
				if err != nil {
					return err
				}
				b.WriteByte(voucherAlphabet[n.Int64()])
			}
			codes = append(codes, b.String())
		}
		tag, err := q.Exec(ctx, `INSERT INTO subscribers_voucher (created_at, updated_at, isp_id, batch_id, code, package_id, status)
			SELECT now(), now(), $1, $2, c, $3, 'unused' FROM unnest($4::text[]) WITH ORDINALITY AS x(c, n) ORDER BY n
			ON CONFLICT (isp_id, code) DO NOTHING`, isp, batch, pkg, codes)
		if err != nil {
			return err
		}
		made += int(tag.RowsAffected())
	}
	return nil
}

func (s *Server) createBatch(r *Request, t *Tenant, b newBatch) (string, error) {
	forPhone := ""
	if b.count == 1 {
		forPhone = payments.NormalizePhone(b.issued)
	}
	var unit any
	var unitText any
	if b.unitPrice != nil {
		unit, unitText = billing.Numeric(*b.unitPrice), billing.Numeric(*b.unitPrice)
	}
	var id string
	err := pgx.BeginFunc(r.Context(), s.DB, func(q pgx.Tx) error {
		if err := q.QueryRow(r.Context(), `INSERT INTO subscribers_voucherbatch (id, created_at, updated_at, isp_id, name, package_id, count,
				valid_until, created_by_id, purpose, unit_price, issued_to, note, for_phone)
			VALUES (gen_random_uuid(), now(), now(), $1, $2, $3, $4, $5, $6, $7, $8::numeric, $9, $10, $11) RETURNING id::text`,
			t.ISP.ID, b.name, b.pkg.ID, b.count, b.validUntil, r.User.ID, b.purpose, unit, messages.Cut(b.issued, 120),
			messages.Cut(b.note, 255), forPhone).Scan(&id); err != nil {
			return err
		}
		if err := makeCodes(r.Context(), q, t.ISP.ID, id, b.pkg.ID, b.count); err != nil {
			return err
		}
		return s.auditIn(r, q, "vouchers.batch_created", &t.ISP.ID, "VoucherBatch", id, b.name, map[string]any{"package": b.pkg.Name,
			"count": b.count, "purpose": b.purpose, "unit_price": unitText, "issued_to": b.issued, "note": b.note})
	})
	return id, err
}

func (s *Server) makeBatch(r *Request) (int, any, error) {
	t, err := s.tenant(r, makeRoles...)
	if err != nil {
		return 0, nil, err
	}
	var in struct {
		PackageID  *string `json:"package_id"`
		Count      *int    `json:"count"`
		Name       *string `json:"name"`
		ValidUntil *string `json:"valid_until"`
	}
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	if in.PackageID == nil {
		return 0, nil, invalid("package_id", "Field required")
	}
	if err := checkRange("count", in.Count, true, 1, maxBatch); err != nil {
		return 0, nil, err
	}
	if err := checkText("name", in.Name, false, 0, 80); err != nil {
		return 0, nil, err
	}
	pkg, err := s.voucherPackage(r.Context(), t.ISP.ID, in.PackageID)
	if err != nil {
		return 0, nil, err
	}
	if !vouchersOn(t.ISP) {
		return 0, nil, errVouchersOff()
	}
	until, err := validUntil(in.ValidUntil)
	if err != nil {
		return 0, nil, err
	}
	name := strings.TrimSpace(orDefault(in.Name, ""))
	if name == "" {
		name = strconv.Itoa(*in.Count) + " x " + pkg.Name + " · " + time.Now().In(messages.Nairobi).Format("02 Jan 2006")
	}
	id, err := s.createBatch(r, t, newBatch{pkg: pkg, count: *in.Count, name: name, purpose: "sale", validUntil: until})
	if err != nil {
		return 0, nil, err
	}
	b, err := s.batchOf(r.Context(), t.ISP.ID, id)
	return 201, b, err
}

// One code for one customer: paid cash, M-Pesa didn't go through, or goodwill.
func (s *Server) issueVoucher(r *Request) (int, any, error) {
	t, err := s.tenant(r, useRoles...)
	if err != nil {
		return 0, nil, err
	}
	var in struct {
		PackageID  *string          `json:"package_id"`
		Purpose    *string          `json:"purpose"`
		Amount     *json.RawMessage `json:"amount_received"`
		IssuedTo   *string          `json:"issued_to"`
		Note       *string          `json:"note"`
		ValidUntil *string          `json:"valid_until"`
	}
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	if in.PackageID == nil {
		return 0, nil, invalid("package_id", "Field required")
	}
	purpose := orDefault(in.Purpose, "cash")
	if purposeLabels[purpose] == "" {
		return 0, nil, invalid("purpose", "Input should be 'sale', 'cash', 'mpesa_issue' or 'goodwill'")
	}
	var amount *int64
	if in.Amount != nil && string(*in.Amount) != "null" {
		raw := strings.Trim(strings.TrimSpace(string(*in.Amount)), `"`)
		c, err := billing.Cents(raw)
		if err != nil {
			return 0, nil, invalid("amount_received", "Input should be a valid decimal")
		}
		if c < 0 || c > 1_000_000*100 {
			return 0, nil, invalid("amount_received", "Input should be between 0 and 1000000")
		}
		amount = &c
	}
	if err := checkText("issued_to", in.IssuedTo, false, 0, 120); err != nil {
		return 0, nil, err
	}
	if err := checkText("note", in.Note, false, 0, 255); err != nil {
		return 0, nil, err
	}
	pkg, err := s.voucherPackage(r.Context(), t.ISP.ID, in.PackageID)
	if err != nil {
		return 0, nil, err
	}
	note, issued := orDefault(in.Note, ""), orDefault(in.IssuedTo, "")
	switch {
	case purpose == "sale":
		return 0, nil, Fail(400, "validation_error", "Use 'Make vouchers' for cards to sell.").With(map[string]any{"field": "purpose"})
	case (purpose == "mpesa_issue" || purpose == "goodwill") && strings.TrimSpace(note) == "":
		return 0, nil, Fail(400, "validation_error", "Add a short note (e.g. the M-Pesa receipt or what went wrong).").
			With(map[string]any{"field": "note"})
	}
	var price int64 // nothing taken for an M-Pesa problem or goodwill
	if purpose == "cash" {
		if amount != nil {
			price = *amount
		} else {
			price = pkg.Price
		}
	}
	if !vouchersOn(t.ISP) {
		return 0, nil, errVouchersOff()
	}
	until, err := validUntil(in.ValidUntil)
	if err != nil {
		return 0, nil, err
	}
	who := strings.TrimSpace(issued)
	if who == "" {
		who = pkg.Name
	}
	id, err := s.createBatch(r, t, newBatch{pkg: pkg, count: 1, purpose: purpose, unitPrice: &price, issued: issued, note: note,
		validUntil: until, name: messages.Cut(purposeLabels[purpose]+": "+who, 80)})
	if err != nil {
		return 0, nil, err
	}
	var code string
	if err := s.DB.QueryRow(r.Context(), `SELECT code FROM subscribers_voucher WHERE batch_id = $1`, id).Scan(&code); err != nil {
		return 0, nil, err
	}
	b, err := s.batchOf(r.Context(), t.ISP.ID, id)
	return 201, map[string]any{"code": code, "batch": b}, err
}

func (s *Server) batchCodes(r *Request) (int, any, error) {
	t, err := s.tenant(r, useRoles...)
	if err != nil {
		return 0, nil, err
	}
	b, err := s.batchOf(r.Context(), t.ISP.ID, r.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	page, err := r.queryInt("page", 1, 1, 1<<31-1)
	if err != nil {
		return 0, nil, err
	}
	size, err := r.queryInt("page_size", 100, 1, 500)
	if err != nil {
		return 0, nil, err
	}
	rows, err := s.DB.Query(r.Context(), `SELECT v.code, v.status, v.used_at,
			COALESCE(NULLIF(s.username, ''), NULLIF(s.mac_address, ''), NULLIF(s.full_name, ''), s.id::text, '')
		FROM subscribers_voucher v LEFT JOIN subscribers_subscriber s ON s.id = v.used_by_id
		WHERE v.batch_id = $1 ORDER BY v.id LIMIT $2 OFFSET $3`, b.ID, size, (page-1)*size)
	if err != nil {
		return 0, nil, err
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (map[string]any, error) {
		var code, status, by string
		var at *time.Time
		err := row.Scan(&code, &status, &at, &by)
		return map[string]any{"code": code, "status": status, "used_at": optTime(at), "used_by": by}, err
	})
	if items == nil {
		items = []map[string]any{}
	}
	return 200, map[string]any{"items": items, "total": b.Count, "page": page, "page_size": size}, err
}

// For printing cards: code, package, price, valid until. Downloads are audited.
func (s *Server) batchCSV(r *Request) (int, any, error) {
	t, err := s.tenant(r, makeRoles...)
	if err != nil {
		return 0, nil, err
	}
	b, err := s.batchOf(r.Context(), t.ISP.ID, r.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	until := ""
	if b.validUntil != nil {
		until = b.validUntil.UTC().Format("2006-01-02")
	}
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	w.UseCRLF = true
	_ = w.Write([]string{"code", "package", "price_kes", "valid_until", "status"})
	rows, err := s.DB.Query(r.Context(), `SELECT code, status FROM subscribers_voucher WHERE batch_id = $1 ORDER BY id`, b.ID)
	if err != nil {
		return 0, nil, err
	}
	for rows.Next() {
		var code, status string
		if err := rows.Scan(&code, &status); err != nil {
			rows.Close()
			return 0, nil, err
		}
		if len(code) > 4 {
			code = code[:4] + "-" + code[4:]
		}
		_ = w.Write([]string{code, b.pkgName, b.pkgPrice, until, status})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, nil, err
	}
	w.Flush()
	if err := s.auditTarget(r, "vouchers.exported", &t.ISP.ID, "VoucherBatch", b.ID, b.Name, map[string]any{"count": b.Count}); err != nil {
		return 0, nil, err
	}
	return 200, download{Name: "vouchers-" + b.ID + ".csv", Type: "text/csv", Data: buf.Bytes()}, nil
}

// Cancel every unused code in a batch (cards lost or stolen). Used codes are unaffected.
func (s *Server) voidBatch(r *Request) (int, any, error) {
	t, err := s.tenant(r, makeRoles...)
	if err != nil {
		return 0, nil, err
	}
	b, err := s.batchOf(r.Context(), t.ISP.ID, r.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	err = pgx.BeginFunc(r.Context(), s.DB, func(q pgx.Tx) error {
		tag, err := q.Exec(r.Context(), `UPDATE subscribers_voucher SET status = 'void', updated_at = now() WHERE batch_id = $1 AND status = 'unused'`, b.ID)
		if err != nil {
			return err
		}
		return s.auditIn(r, q, "vouchers.batch_voided", &t.ISP.ID, "VoucherBatch", b.ID, b.Name, map[string]any{"voided": tag.RowsAffected()})
	})
	if err != nil {
		return 0, nil, err
	}
	b, err = s.batchOf(r.Context(), t.ISP.ID, b.ID)
	return 200, b, err
}

// Staff use a code for a customer (the customer read it out on the phone, say).
func (s *Server) staffRedeem(r *Request) (int, any, error) {
	t, err := s.tenant(r, useRoles...)
	if err != nil {
		return 0, nil, err
	}
	var in struct {
		Code         *string `json:"code"`
		SubscriberID *string `json:"subscriber_id"`
	}
	if err := r.decode(&in); err != nil {
		return 0, nil, err
	}
	if err := checkText("code", in.Code, true, 4, 20); err != nil {
		return 0, nil, err
	}
	if in.SubscriberID == nil {
		return 0, nil, invalid("subscriber_id", "Field required")
	}
	if !isUUID(*in.SubscriberID) {
		return 0, nil, invalid("subscriber_id", "Input should be a valid UUID")
	}
	var found bool
	if err := s.DB.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM subscribers_subscriber WHERE isp_id = $1 AND id = $2)`,
		t.ISP.ID, *in.SubscriberID).Scan(&found); err != nil {
		return 0, nil, err
	}
	if !found {
		return 0, nil, notFound("Customer not found.")
	}
	if !vouchersOn(t.ISP) {
		return 0, nil, errVouchersOff()
	}
	code := strings.NewReplacer("-", "", " ", "").Replace(strings.ToUpper(strings.TrimSpace(*in.Code)))
	if err := s.redeem(r.Context(), t.ISP.ID, code, *in.SubscriberID, &r.User.ID); err != nil {
		return 0, nil, err
	}
	var name string
	var until time.Time
	if err := s.DB.QueryRow(r.Context(), `SELECT package_name, expires_at FROM subscribers_subscription WHERE subscriber_id = $1
		ORDER BY created_at DESC LIMIT 1`, *in.SubscriberID).Scan(&name, &until); err != nil {
		return 0, nil, err
	}
	return 200, map[string]any{"package": name, "expires_at": Time(until)}, nil
}
