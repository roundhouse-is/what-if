package cli

import (
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/roundhouse-is/what-if/internal/decide"
	"github.com/roundhouse-is/what-if/internal/wire"
)

type indexedLine struct {
	num       int
	startRune int
	endRune   int
	runes     []rune
	expanded  string
}

type lineSpanAnnotation struct {
	startCol int
	width    int
	label    string
	score    float64
}

func shouldUseColor(w io.Writer) bool {
	if os.Getenv("NO_COLOR") != "" || strings.EqualFold(os.Getenv("TERM"), "dumb") {
		return false
	}
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return (info.Mode() & os.ModeCharDevice) != 0
}

func renderSpanHighlights(w io.Writer, state string, answers *wire.OrderedMap[decide.EnrichedAnswer], useColor bool) {
	if answers == nil || state == "" {
		return
	}
	runes := []rune(state)
	lines := indexStateLines(runes)
	if len(lines) == 0 {
		return
	}
	maxEnd := lines[len(lines)-1].endRune
	numWidth := len(strconv.Itoa(lines[len(lines)-1].num))

	for _, entry := range answers.Entries {
		ans := entry.Value
		if ans.Type != "span" || len(ans.Spans) == 0 {
			continue
		}

		// Group normalized spans onto the lines they intersect.
		byLine := make(map[int][]lineSpanAnnotation)
		var lineOrder []int
		for _, sp := range ans.Spans {
			start, end := clampSpanRange(sp.Start, sp.End, maxEnd)
			for _, ln := range lines {
				if !spanIntersectsLine(start, end, ln) {
					continue
				}
				ovStart := max(0, start-ln.startRune)
				ovEnd := min(len(ln.runes), end-ln.startRune)
				if start == end {
					ovStart = min(len(ln.runes), max(0, start-ln.startRune))
					ovEnd = ovStart
				}
				startCol := displayWidth(ln.runes[:ovStart])
				spanW := displayWidth(ln.runes[ovStart:ovEnd])
				if spanW < 1 {
					spanW = 1
				}
				if _, exists := byLine[ln.num]; !exists {
					lineOrder = append(lineOrder, ln.num)
				}
				byLine[ln.num] = append(byLine[ln.num], lineSpanAnnotation{
					startCol: startCol,
					width:    spanW,
					label:    sp.Label,
					score:    sp.Score,
				})
			}
		}

		if len(lineOrder) == 0 {
			continue
		}
		sort.Ints(lineOrder)

		_, _ = fmt.Fprintf(w, "\nspans[%s]:\n", entry.Key)
		for _, lnNum := range lineOrder {
			ln := lines[lnNum-1]
			_, _ = fmt.Fprintf(w, "  %*d | %s\n", numWidth, ln.num, ln.expanded)
			anns := byLine[lnNum]
			sort.SliceStable(anns, func(i, j int) bool {
				if anns[i].startCol != anns[j].startCol {
					return anns[i].startCol < anns[j].startCol
				}
				return anns[i].width < anns[j].width
			})
			for _, ann := range anns {
				carets := strings.Repeat("^", ann.width)
				tag := fmt.Sprintf("%s %s (%.3f)", carets, ann.label, ann.score)
				if useColor {
					tag = "\x1b[1;36m" + tag + "\x1b[0m"
				}
				_, _ = fmt.Fprintf(w, "  %*s | %s%s\n", numWidth, "", strings.Repeat(" ", ann.startCol), tag)
			}
		}
	}
}

func indexStateLines(runes []rune) []indexedLine {
	var lines []indexedLine
	lineNum := 1
	start := 0
	for i := 0; i < len(runes); i++ {
		if runes[i] == '\r' && i+1 < len(runes) && runes[i+1] == '\n' {
			lnRunes := runes[start:i]
			lines = append(lines, indexedLine{
				num:       lineNum,
				startRune: start,
				endRune:   i,
				runes:     lnRunes,
				expanded:  expandTabs(lnRunes),
			})
			lineNum++
			i++
			start = i + 1
			continue
		}
		if runes[i] == '\n' {
			lnRunes := runes[start:i]
			lines = append(lines, indexedLine{
				num:       lineNum,
				startRune: start,
				endRune:   i,
				runes:     lnRunes,
				expanded:  expandTabs(lnRunes),
			})
			lineNum++
			start = i + 1
		}
	}
	if start < len(runes) || len(lines) == 0 {
		lnRunes := runes[start:]
		lines = append(lines, indexedLine{
			num:       lineNum,
			startRune: start,
			endRune:   len(runes),
			runes:     lnRunes,
			expanded:  expandTabs(lnRunes),
		})
	}
	return lines
}

func clampSpanRange(rawStart, rawEnd int64, totalRunes int) (int, int) {
	s := clampInt64ToRange(rawStart, totalRunes)
	e := clampInt64ToRange(rawEnd, totalRunes)
	if e < s {
		return e, s
	}
	return s, e
}

func clampInt64ToRange(v int64, maxVal int) int {
	if v <= 0 {
		return 0
	}
	if v >= int64(maxVal) {
		return maxVal
	}
	return int(v)
}

func spanIntersectsLine(start, end int, ln indexedLine) bool {
	if start == end {
		return start >= ln.startRune && start <= ln.endRune
	}
	return start < ln.endRune && end > ln.startRune
}

func expandTabs(runes []rune) string {
	var b strings.Builder
	for _, r := range runes {
		if r == '\t' {
			b.WriteString("    ")
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func displayWidth(runes []rune) int {
	w := 0
	for _, r := range runes {
		w += runeDisplayWidth(r)
	}
	return w
}

func runeDisplayWidth(r rune) int {
	if r == '\t' {
		return 4
	}
	if r < 0x20 || r == 0x7f {
		return 0
	}
	if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || unicode.Is(unicode.Cf, r) {
		return 0
	}
	if isWideRune(r) {
		return 2
	}
	return 1
}

func isWideRune(r rune) bool {
	return (r >= 0x1100 && r <= 0x115F) ||
		(r >= 0x2E80 && r <= 0xA4CF && r != 0x303F) ||
		(r >= 0xAC00 && r <= 0xD7A3) ||
		(r >= 0xF900 && r <= 0xFAFF) ||
		(r >= 0xFE10 && r <= 0xFE19) ||
		(r >= 0xFE30 && r <= 0xFE6F) ||
		(r >= 0xFF01 && r <= 0xFF60) ||
		(r >= 0xFFE0 && r <= 0xFFE6) ||
		(r >= 0x1F300 && r <= 0x1FAFF) ||
		(r >= 0x20000 && r <= 0x3FFFF)
}
