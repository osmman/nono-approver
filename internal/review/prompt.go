package review

import "strings"

type Kind string

const (
	Network  Kind = "Network approval"
	Command  Kind = "Command approval"
	Endpoint Kind = "Endpoint approval"
	Commit   Kind = "Commit signing review"
	Push     Kind = "Git push review"
)

// Decision is the operator's answer to one prompt. Only network reviews
// support AllowForRun and DenyForRun, which the requesting nono proxy scopes
// to its host and port.
type Decision uint8

const (
	Deny Decision = iota
	AllowOnce
	AllowForRun
	DenyForRun
)

// Prompt holds the validated display content for one approval request.
type Prompt struct {
	Kind        Kind
	Summary     string
	Subject     string // Short action name for the queue, when known.
	QueueScope  string // Optional destination context for otherwise identical actions.
	Target      string // Escaped destination for the review window.
	NoticeTitle string
	Notice      string // Scope or missing information relevant to the decision.
	Sections    []Section
	DiffViewer  DiffViewer
}

// DiffViewer names an external tool that can display the file changes of a
// review next to the app's own dialog. The zero value shows no viewer button.
type DiffViewer struct {
	Label   string
	Command []string
	Before  string // Directory with the parent-side files
	After   string // Directory with the commit-side files
}

// Command placeholders replaced with the Before and After directories.
const (
	BeforePlaceholder = "{before}"
	AfterPlaceholder  = "{after}"
)

type Section struct {
	Title  string
	Fields []Field
	Text   string
}

type Field struct {
	Label, Value string
}

// Details returns a plain-text description of the sections.
func (p Prompt) Details() string {
	var out strings.Builder
	for i, section := range p.Sections {
		if i != 0 {
			out.WriteString("\n\n")
		}
		out.WriteString(section.Title)
		for _, field := range section.Fields {
			out.WriteByte('\n')
			out.WriteString(field.Label)
			out.WriteString(": ")
			out.WriteString(field.Value)
		}
		if section.Text != "" {
			out.WriteByte('\n')
			out.WriteString(section.Text)
		}
	}
	return out.String()
}
