// Package ui centralizes terminal styling. Colors are provided by
// lipgloss and automatically degrade: non-TTY output (CI logs) and
// NO_COLOR strip all styling.
package ui

import (
	"fmt"
	"io"
	"os"

	"github.com/charmbracelet/lipgloss"
)

// stdout styles (plan tree, push progress).
var (
	StyleTitle = lipgloss.NewStyle().Bold(true)
	StyleDim   = lipgloss.NewStyle().Foreground(lipgloss.Color("241"))
	StyleBadge = lipgloss.NewStyle().Foreground(lipgloss.Color("241"))

	StyleCreate = lipgloss.NewStyle().Foreground(lipgloss.Color("42")).Bold(true)  // green
	StyleUpdate = lipgloss.NewStyle().Foreground(lipgloss.Color("214")).Bold(true) // yellow
	StyleMove   = lipgloss.NewStyle().Foreground(lipgloss.Color("213")).Bold(true) // magenta
	StyleAdopt  = lipgloss.NewStyle().Foreground(lipgloss.Color("39")).Bold(true)  // blue
	StylePrune  = lipgloss.NewStyle().Foreground(lipgloss.Color("196"))            // red
	StyleOK     = lipgloss.NewStyle().Foreground(lipgloss.Color("42"))             // green
	StyleNoop   = lipgloss.NewStyle().Foreground(lipgloss.Color("241"))            // dim
	StyleAttach = lipgloss.NewStyle().Foreground(lipgloss.Color("86"))             // cyan
	StyleCount  = lipgloss.NewStyle().Bold(true)
)

// stderr renderer keeps diagnostics uncolored when stderr is piped.
var errRenderer = lipgloss.NewRenderer(os.Stderr)

var (
	styleWarn  = errRenderer.NewStyle().Foreground(lipgloss.Color("214"))
	styleError = errRenderer.NewStyle().Foreground(lipgloss.Color("196")).Bold(true)
)

// Fwarn prints a warning line to w.
func Fwarn(w io.Writer, format string, args ...any) {
	fmt.Fprintln(w, styleWarn.Render("WARN ")+fmt.Sprintf(format, args...))
}

// Ferr prints an error line to w.
func Ferr(w io.Writer, format string, args ...any) {
	fmt.Fprintln(w, styleError.Render("ERROR ")+fmt.Sprintf(format, args...))
}

// Tree connectors for the plan output. Branch glyphs are joined with a
// single space; continuation prefixes are one column wider to align.
const (
	GuideBranch = "├─"
	GuideLast   = "└─"
	GuideVert   = "│  "
	GuideSpace  = "   "
)
