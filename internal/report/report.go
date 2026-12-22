// Package report writes benchmark results as a text table, CSV or JSON.
package report

import (
	"encoding/json"
	"fmt"
	"io"
	"runtime"

	"github.com/sinerova/querymark/internal/analysis"
	"github.com/sinerova/querymark/internal/bench"
)

// Format is an output format.
type Format string

// Output formats.
const (
	FormatTable Format = "table"
	FormatCSV   Format = "csv"
	FormatJSON  Format = "json"
)

// ParseFormat validates a format name.
func ParseFormat(s string) (Format, error) {
	switch f := Format(s); f {
	case FormatTable, FormatCSV, FormatJSON:
		return f, nil
	}
	return "", fmt.Errorf("unknown format %q (want table, csv or json)", s)
}

// Document is a complete, self-describing benchmark report. It is the JSON
// output format and the file format of saved runs.
type Document struct {
	Tool     string             `json:"tool"`
	Version  string             `json:"version"`
	OS       string             `json:"os"`
	Arch     string             `json:"arch"`
	Result   *bench.Result      `json:"result"`
	Analysis *analysis.Analysis `json:"analysis"`
}

// NewDocument analyzes res and wraps it in a Document.
func NewDocument(version string, res *bench.Result) *Document {
	return &Document{
		Tool:     "querymark",
		Version:  version,
		OS:       runtime.GOOS,
		Arch:     runtime.GOARCH,
		Result:   res,
		Analysis: analysis.Analyze(res),
	}
}

// Write writes doc in format f.
func Write(w io.Writer, f Format, doc *Document) error {
	switch f {
	case FormatCSV:
		return CSV(w, doc.Result)
	case FormatJSON:
		return JSON(w, doc)
	}
	return Table(w, doc)
}

// JSON writes doc as indented JSON.
func JSON(w io.Writer, doc *Document) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(doc)
}

// ReadJSON reads a Document written by JSON. It analyzes the results afresh
// rather than trust the analysis in the file, which may be damaged or date
// from a version that drew other conclusions.
func ReadJSON(r io.Reader) (*Document, error) {
	var doc Document
	if err := json.NewDecoder(r).Decode(&doc); err != nil {
		return nil, err
	}
	if doc.Tool != "querymark" || doc.Result == nil {
		return nil, fmt.Errorf("not a Querymark report")
	}
	doc.Analysis = analysis.Analyze(doc.Result)
	return &doc, nil
}
