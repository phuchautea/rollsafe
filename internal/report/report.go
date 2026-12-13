package report

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/phuchautea/rollsafe/internal/engine"
)

// Format identifies the report output format.
type Format string

const (
	FormatText     Format = "text"
	FormatJSON     Format = "json"
	FormatSARIF    Format = "sarif"
	FormatMarkdown Format = "markdown"
	FormatGitLab   Format = "gitlab"
)

// Render writes the evaluation result to w in the requested format.
func Render(w io.Writer, res engine.Result, format Format, version string) error {
	switch Format(strings.ToLower(string(format))) {
	case "", FormatText:
		return renderText(w, res, shouldColor(w))
	case FormatJSON:
		return renderJSON(w, res)
	case FormatSARIF:
		return renderSARIF(w, res, version)
	case FormatMarkdown:
		return renderMarkdown(w, res)
	case FormatGitLab:
		return renderGitLab(w, res)
	default:
		return fmt.Errorf("unsupported format %q (expected text, json, sarif, markdown, or gitlab)", format)
	}
}

func shouldColor(w io.Writer) bool {
	if os.Getenv("NO_COLOR") != "" || os.Getenv("CI") != "" && os.Getenv("FORCE_COLOR") == "" {
		return false
	}
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	stat, err := f.Stat()
	if err != nil {
		return false
	}
	return (stat.Mode() & os.ModeCharDevice) != 0
}
