package log

import "encoding/json"

// ReadCost reads an optional USD amount from a gateway. An unknown
// extension must not cost us the token counts beside it.
func (u *Usage) ReadCost(raw json.RawMessage) {
	var n *float64
	if json.Unmarshal(raw, &n) == nil && n != nil && *n >= 0 {
		u.Cost, u.Free = *n, *n == 0
	}
}
