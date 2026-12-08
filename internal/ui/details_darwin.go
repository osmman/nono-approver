package ui

import (
	"strings"

	approval "github.com/osmman/nono-approver/internal/review"
	"github.com/tmc/apple/appkit"
	"github.com/tmc/apple/foundation"
	"github.com/tmc/apple/objc"
	"github.com/tmc/apple/objectivec"
)

func setReviewDetails(text appkit.NSTextView, prompt approval.Prompt) {
	content, runs := reviewDetails(prompt)
	objc.AutoreleasePool(func() {
		fonts, colors := appkit.GetNSFontClass(), appkit.GetNSColorClass()
		mono := fonts.MonospacedSystemFontOfSizeWeight(13, appkit.NSFontWeights.Regular)
		title := fonts.SystemFontOfSizeWeight(14, appkit.NSFontWeights.Bold)
		label := fonts.SystemFontOfSizeWeight(13, appkit.NSFontWeights.Medium)

		heading := appkit.NewNSMutableParagraphStyle()
		defer heading.Release()
		heading.SetParagraphSpacingBefore(12)
		heading.SetParagraphSpacing(5)

		const valueColumn = 144
		row := appkit.NewNSMutableParagraphStyle()
		defer row.Release()
		stop := appkit.NewNSTextTabWithTextAlignmentLocationOptions(appkit.NSTextAlignmentLeft, valueColumn, nil)
		defer stop.Release()
		row.SetTabStops([]appkit.NSTextTab{stop})
		row.SetDefaultTabInterval(32)
		row.SetHeadIndent(valueColumn)
		row.SetParagraphSpacing(3)

		body := appkit.NewNSMutableParagraphStyle()
		defer body.Release()
		body.SetFirstLineHeadIndent(8)
		body.SetHeadIndent(8)
		body.SetLineSpacing(2)

		font, foreground := appkit.FontAttributeName, appkit.ForegroundColorAttributeName
		paragraph := appkit.ParagraphStyleAttributeName
		underline, underlineColor := appkit.UnderlineStyleAttributeName, appkit.UnderlineColorAttributeName
		styles := [...]foundation.NSDictionary{
			plainDetail: detailAttributes(detailAttribute{font, mono}, detailAttribute{foreground, colors.TextColor()},
				detailAttribute{appkit.LigatureAttributeName, foundation.GetNSNumberClass().NumberWithInt(0)}),
			headingDetail: detailAttributes(detailAttribute{font, title}, detailAttribute{paragraph, heading}),
			labelDetail:   detailAttributes(detailAttribute{font, label}, detailAttribute{foreground, colors.SecondaryLabelColor()}),
			rowsDetail:    detailAttributes(detailAttribute{paragraph, row}),
			bodyDetail:    detailAttributes(detailAttribute{paragraph, body}),
			whitespaceDetail: detailAttributes(
				detailAttribute{underline, foundation.GetNSNumberClass().NumberWithInt(int32(appkit.NSUnderlineStyleSingle | appkit.NSUnderlineStylePatternDot))},
				detailAttribute{underlineColor, colors.SecondaryLabelColor()}),
		}

		attributed := foundation.NewNSMutableAttributedStringWithStringAttributes(content, styles[plainDetail])
		defer attributed.Release()
		attributed.BeginEditing()
		for _, run := range runs {
			attributed.AddAttributesRange(styles[run.style], run.span)
		}
		attributed.EndEditing()
		text.SetRichText(true)
		text.SetUsesAdaptiveColorMappingForDarkAppearance(false)
		text.LayoutManager().SetAllowsNonContiguousLayout(true)
		text.TextStorage().SetAttributedString(attributed)
	})
}

type detailAttribute struct {
	key   foundation.NSAttributedStringKey
	value objectivec.IObject
}

func detailAttributes(attributes ...detailAttribute) foundation.NSDictionary {
	keys := make([]objectivec.IObject, len(attributes))
	values := make([]objectivec.IObject, len(attributes))
	for i, attr := range attributes {
		keys[i] = objectivec.ObjectFromID(objc.String(attr.key))
		values[i] = attr.value
	}
	return foundation.GetNSDictionaryClass().DictionaryWithObjectsForKeys(values, keys)
}

type detailStyle uint8

const (
	plainDetail detailStyle = iota
	headingDetail
	labelDetail
	rowsDetail
	bodyDetail
	whitespaceDetail
)

type detailRun struct {
	style detailStyle
	span  foundation.NSRange
}

type detailText struct {
	text   strings.Builder
	length uint
	runs   []detailRun
}

func (d *detailText) append(s string) uint {
	d.text.WriteString(s)
	start := d.length
	d.length += utf16Length(s)
	return start
}

func (d *detailText) style(from, to uint, style detailStyle) {
	if from == to || style == plainDetail {
		return
	}
	if n := len(d.runs); n > 0 {
		last := &d.runs[n-1]
		if last.style == style && last.span.Location+last.span.Length == from {
			last.span.Length += to - from
			return
		}
	}
	d.runs = append(d.runs, detailRun{style, foundation.NSRange{Location: from, Length: to - from}})
}

func reviewDetails(prompt approval.Prompt) (string, []detailRun) {
	// Limit optional attributes independently of the literal text.
	labels, edgeRuns := 128, 512
	var d detailText
	for i, section := range prompt.Sections {
		if section.Title != "" {
			start := d.append(reviewDisplayText(section.Title) + "\n")
			d.style(start, d.length, headingDetail)
		}
		rows := d.length
		for _, field := range section.Fields {
			start := d.append(reviewDisplayText(field.Label))
			if labels > 0 {
				d.style(start, d.length, labelDetail)
				labels--
			}
			d.append("\t")
			d.append(reviewDisplayText(field.Value))
			d.append("\n")
		}
		d.style(rows, d.length, rowsDetail)
		s := reviewDisplayText(section.Text)
		start := d.append(s)
		d.style(start, d.length, bodyDetail)
		edgeRuns -= d.markBodyEdgeSpaces(s, start, edgeRuns)
		if s != "" && i+1 < len(prompt.Sections) {
			// Separate the next heading without consuming a literal trailing newline.
			d.append("\n")
		}
	}
	return d.text.String(), d.runs
}

func utf16Length(s string) uint {
	var n uint
	for _, r := range s {
		n++
		if r > 0xffff {
			n++
		}
	}
	return n
}

// markBodyEdgeSpaces underlines edge whitespace on body lines, such as
// the commit message, within a run budget.
func (d *detailText) markBodyEdgeSpaces(s string, start uint, limit int) int {
	before := len(d.runs)
	for line := range strings.SplitAfterSeq(s, "\n") {
		if len(d.runs)-before >= limit {
			break
		}
		d.markEdgeSpaces(strings.TrimSuffix(line, "\n"), start)
		start += utf16Length(line)
	}
	return len(d.runs) - before
}

// markEdgeSpaces underlines the leading and trailing spaces of one line so
// untrusted edge whitespace stays visible without escaping it into text.
// Only the renderer applies this style, so file content cannot forge it.
func (d *detailText) markEdgeSpaces(line string, base uint) {
	if line == "" {
		return
	}
	lead := len(line) - len(strings.TrimLeft(line, " "))
	trail := len(line) - len(strings.TrimRight(line, " "))
	if lead == len(line) { // Spaces only; one run covers the whole line.
		d.style(base, base+uint(lead), whitespaceDetail)
		return
	}
	if lead > 0 {
		d.style(base, base+uint(lead), whitespaceDetail)
	}
	if trail > 0 {
		end := base + utf16Length(line)
		d.style(end-uint(trail), end, whitespaceDetail)
	}
}
