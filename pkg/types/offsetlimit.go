package types

import (
	"fmt"
	"net/url"
)

////////////////////////////////////////////////////////////////////////////////
// TYPES

type OffsetLimit struct {
	Offset uint64  `json:"offset,omitempty" help:"Offset within the result set" jsonschema:"Offset for pagination" example:"0"`
	Limit  *uint64 `json:"limit,omitempty" help:"Number of items to return" jsonschema:"Limit for pagination" example:"100"`
}

////////////////////////////////////////////////////////////////////////////////
// PUBLIC METHODS

// Query sets offset and limit query parameters on the provided map.
func (r *OffsetLimit) Query(params url.Values) {
	if r.Limit != nil {
		params.Set("limit", fmt.Sprintf("%v", Value(r.Limit)))
	}
	if r.Offset != 0 {
		params.Set("offset", fmt.Sprintf("%v", r.Offset))
	}
}

// Clamp restricts the limit to the number of rows available after offset.
func (r *OffsetLimit) Clamp(total uint64) {
	if r.Limit == nil {
		return
	}

	// Available rows are constrained by total count and current offset.
	available := total
	if r.Offset >= total {
		available = 0
	} else {
		available = total - r.Offset
	}

	*r.Limit = min(*r.Limit, available)
}
