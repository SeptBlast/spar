package metrics

import "strconv"

// quote renders v as a double-quoted PromQL string literal. PromQL uses Go's
// escaping, so no label value can end the literal or the selector around it.
func quote(v string) string { return strconv.Quote(v) }
