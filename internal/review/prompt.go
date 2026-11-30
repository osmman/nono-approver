package review

import "strings"

type Kind string

const (
	Network Kind = "Network approval"
	Command Kind = "Command approval"
	Commit  Kind = "Commit signing review"
	Push    Kind = "Git push review"
)

// Prompt holds the validated display content for one approval request.
type Prompt struct {
	Kind     Kind
	Summary  string
	Sections []Section
}

type Section struct {
	Title  string
	Fields []Field
	Text   string
	Diff   bool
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
