package execb

// Engine-held approval subject lock (P7-REM-F03, v3 §10.4).
// The binder declares the subject row (table + PK); the ENGINE
// holds it FOR SHARE from revalidation through commit, so no
// subject mutation commits unnoticed — regardless of Miniapp
// locking discipline. Identifiers are strictly validated
// (injection-proof quoting); key values canonicalize to
// string/int64 across the JSONB round-trip (fail-closed on
// anything else — PKs are strings or integers).

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"

	sdk "github.com/PithomLabs/miniapp-studio/sdk"
)

var (
	identRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	tableRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)?$`)
)

// ErrSubjectRowMissing reports a lock target with no row (the
// subject vanished — approving nothing is fail-closed reject).
var ErrSubjectRowMissing = fmt.Errorf("execb: approval subject row missing")

// canonicalKey validates + canonicalizes one key value
// (string or any int width → string/int64; JSON float64
// integrals fold back to int64; everything else refused).
func canonicalKey(v any) (any, error) {
	switch t := v.(type) {
	case string:
		return t, nil
	case int:
		return int64(t), nil
	case int8:
		return int64(t), nil
	case int16:
		return int64(t), nil
	case int32:
		return int64(t), nil
	case int64:
		return t, nil
	case uint:
		return int64(t), nil
	case uint8:
		return int64(t), nil
	case uint16:
		return int64(t), nil
	case uint32:
		return int64(t), nil
	case uint64:
		if t > 1<<63-1 {
			return nil, fmt.Errorf("execb: subject key %d overflows int64", t)
		}
		return int64(t), nil
	case float64:
		if t == float64(int64(t)) {
			return int64(t), nil
		}
		return nil, fmt.Errorf("execb: non-integral subject key %v refused", t)
	default:
		return nil, fmt.Errorf("execb: subject key type %T refused (string/int only)", v)
	}
}

// splitSubjectRef validates coordinates into locked SQL parts
// (quoted table, sorted columns, canonical values).
func splitSubjectRef(ref sdk.ApprovalSubjectRef) (quoted string, cols []string, vals []any, err error) {
	if !tableRe.MatchString(ref.Table) {
		return "", nil, nil, fmt.Errorf("execb: subject table %q rejected (identifier required)", ref.Table)
	}
	if len(ref.Key) == 0 {
		return "", nil, nil, fmt.Errorf("execb: subject key empty (row unaddressable — inadmissible)")
	}
	cols = make([]string, 0, len(ref.Key))
	for c := range ref.Key {
		if !identRe.MatchString(c) {
			return "", nil, nil, fmt.Errorf("execb: subject column %q rejected (identifier required)", c)
		}
		cols = append(cols, c)
	}
	sort.Strings(cols)
	vals = make([]any, 0, len(cols))
	for _, c := range cols {
		cv, cerr := canonicalKey(ref.Key[c])
		if cerr != nil {
			return "", nil, nil, cerr
		}
		vals = append(vals, cv)
	}
	quoted = quoteIdentParts(ref.Table)
	return quoted, cols, vals, nil
}

// quoteIdentParts double-quotes each dot-separated identifier
// part (inputs pre-validated by tableRe — no quote chars).
func quoteIdentParts(table string) string {
	parts := strings.Split(table, ".")
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += "."
		}
		out += `"` + p + `"`
	}
	return out
}

// encodeSubjectKey marshals canonical key values for JSONB
// storage (round-trip stable: decode folds back identically).
func encodeSubjectKey(key map[string]any) (string, error) {
	canon := map[string]any{}
	for c, v := range key {
		cv, err := canonicalKey(v)
		if err != nil {
			return "", err
		}
		canon[c] = cv
	}
	raw, err := json.Marshal(canon)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// decodeSubjectKey parses stored JSONB back to a canonical map.
func decodeSubjectKey(raw string) (map[string]any, error) {
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil, err
	}
	out := map[string]any{}
	for c, v := range m {
		cv, err := canonicalKey(v)
		if err != nil {
			return nil, err
		}
		out[c] = cv
	}
	return out, nil
}

// lockSubjectRow FOR SHAREs the declared subject row in-tx
// (held through commit — concurrent domain mutations of that
// row block until this tx ends, linearizing after it).
// Missing row ⇒ ErrSubjectRowMissing (fail closed, never
// approve nothing); lock/statement timeouts surface as tx
// errors (bounded by the caller tx's timeouts).
func lockSubjectRow(ctx context.Context, tx pgx.Tx, ref sdk.ApprovalSubjectRef) error {
	quoted, cols, vals, err := splitSubjectRef(ref)
	if err != nil {
		return err
	}
	q := `SELECT 1 FROM ` + quoted + ` WHERE `
	for i, c := range cols {
		if i > 0 {
			q += ` AND `
		}
		q += fmt.Sprintf(`"%s" = $%d`, c, i+1)
	}
	q += ` FOR SHARE`
	var one int
	if err := tx.QueryRow(ctx, q, vals...).Scan(&one); err != nil {
		if isNoRows(err) {
			return ErrSubjectRowMissing
		}
		return err
	}
	return nil
}
