package report

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/phuchautea/rollsafe/internal/engine"
)

type sarifLog struct {
	Version string     `json:"version"`
	Schema  string     `json:"$schema"`
	Runs    []sarifRun `json:"runs"`
}

type sarifRun struct {
	Tool    sarifTool     `json:"tool"`
	Results []sarifResult `json:"results"`
}

type sarifTool struct {
	Driver sarifDriver `json:"driver"`
}

type sarifDriver struct {
	Name           string      `json:"name"`
	Version        string      `json:"version"`
	InformationURI string      `json:"informationUri"`
	Rules          []sarifRule `json:"rules"`
}

type sarifRule struct {
	ID               string       `json:"id"`
	ShortDescription sarifMessage `json:"shortDescription"`
}

type sarifResult struct {
	RuleID    string          `json:"ruleId"`
	Level     string          `json:"level"`
	Message   sarifMessage    `json:"message"`
	Locations []sarifLocation `json:"locations"`
}

type sarifMessage struct {
	Text string `json:"text"`
}

type sarifLocation struct {
	PhysicalLocation sarifPhysicalLocation `json:"physicalLocation"`
}

type sarifPhysicalLocation struct {
	ArtifactLocation sarifArtifactLocation `json:"artifactLocation"`
	Region           sarifRegion           `json:"region"`
}

type sarifArtifactLocation struct {
	URI string `json:"uri"`
}

type sarifRegion struct {
	StartLine int `json:"startLine"`
}

func renderSARIF(w io.Writer, res engine.Result, version string) error {
	if version == "" {
		version = "0.1.0"
	}

	ruleSet := make(map[string]sarifRule)
	results := make([]sarifResult, 0, len(res.Findings))

	for _, f := range res.Findings {
		if _, exists := ruleSet[f.RuleID]; !exists {
			ruleSet[f.RuleID] = sarifRule{
				ID:               f.RuleID,
				ShortDescription: sarifMessage{Text: ruleDescription(f.RuleID)},
			}
		}

		level := "error"
		if f.Severity == engine.SeverityWarning {
			level = "warning"
		}

		var msg strings.Builder
		msg.WriteString(f.Message)
		if len(f.BaseRefs) > 0 {
			fmt.Fprintf(&msg, " Production refs: %s:%d", f.BaseRefs[0].File, f.BaseRefs[0].Line)
			if len(f.BaseRefs) > 1 {
				fmt.Fprintf(&msg, " (+%d more).", len(f.BaseRefs)-1)
			}
		}
		if len(f.HeadRefs) > 0 {
			fmt.Fprintf(&msg, " Current code refs: %s:%d", f.HeadRefs[0].File, f.HeadRefs[0].Line)
			if len(f.HeadRefs) > 1 {
				fmt.Fprintf(&msg, " (+%d more).", len(f.HeadRefs)-1)
			}
		}

		line := f.Line
		if line < 1 {
			line = 1
		}

		results = append(results, sarifResult{
			RuleID:  f.RuleID,
			Level:   level,
			Message: sarifMessage{Text: msg.String()},
			Locations: []sarifLocation{
				{
					PhysicalLocation: sarifPhysicalLocation{
						ArtifactLocation: sarifArtifactLocation{URI: f.MigrationFile},
						Region:           sarifRegion{StartLine: line},
					},
				},
			},
		})
	}

	rules := make([]sarifRule, 0, len(ruleSet))
	for _, id := range []string{"RS001", "RS002", "RS003", "RS004", "RS005", "RS006"} {
		if r, ok := ruleSet[id]; ok {
			rules = append(rules, r)
		}
	}

	log := sarifLog{
		Version: "2.1.0",
		Schema:  "https://json.schemastore.org/sarif-2.1.0.json",
		Runs: []sarifRun{
			{
				Tool: sarifTool{
					Driver: sarifDriver{
						Name:           "rollsafe",
						Version:        version,
						InformationURI: "https://github.com/phuchautea/rollsafe",
						Rules:          rules,
					},
				},
				Results: results,
			},
		},
	}

	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(log)
}

func ruleDescription(id string) string {
	switch id {
	case "RS001":
		return "DROP COLUMN still referenced by running or new application code"
	case "RS002":
		return "RENAME COLUMN still referenced by old name in application code"
	case "RS003":
		return "DROP/RENAME TABLE still referenced by application code"
	case "RS004":
		return "ADD COLUMN NOT NULL without DEFAULT breaks existing INSERT statements"
	case "RS005":
		return "ALTER COLUMN NOT NULL or type change risks rolling-deploy failure"
	case "RS006":
		return "DDL statement acquires a blocking table lock"
	default:
		return "Migration rolling-deploy safety violation"
	}
}
