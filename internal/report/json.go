package report

import (
	"encoding/json"
	"io"

	"github.com/phuchautea/rollsafe/internal/engine"
)

func renderJSON(w io.Writer, res engine.Result) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(res)
}
