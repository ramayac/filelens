package markdown

import (
	"bytes"
	"fmt"
	"strings"
	"unicode/utf8"
)

type mermaidNode struct {
	id       string
	label    string
	decision bool // {...}
}

type mermaidEdge struct {
	from  string
	to    string
	label string
}

// RenderMermaidBlocks replaces ```mermaid ... ``` fenced blocks in Markdown src
// with pure-Go Unicode box-drawing diagrams (flowchart/graph TD/LR and sequenceDiagram).
// Unsupported diagram types are left untouched.
func RenderMermaidBlocks(src []byte) []byte {
	lines := strings.Split(string(src), "\n")
	var out bytes.Buffer
	inMermaid := false
	var block []string

	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !inMermaid {
			if strings.HasPrefix(trimmed, "```mermaid") || strings.HasPrefix(trimmed, "~~~mermaid") {
				inMermaid = true
				block = block[:0]
				continue
			}
			out.WriteString(line)
			if i < len(lines)-1 {
				out.WriteByte('\n')
			}
			continue
		}

		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inMermaid = false
			if rendered, ok := RenderMermaid(strings.Join(block, "\n")); ok {
				out.WriteString(rendered)
			} else {
				// Graceful fallback: keep original fenced block
				out.WriteString("```mermaid\n")
				out.WriteString(strings.Join(block, "\n"))
				out.WriteString("\n```")
			}
			if i < len(lines)-1 {
				out.WriteByte('\n')
			}
			continue
		}
		block = append(block, line)
	}

	// Unclosed fence fallback
	if inMermaid {
		out.WriteString("```mermaid\n")
		out.WriteString(strings.Join(block, "\n"))
	}
	return out.Bytes()
}

// RenderMermaid renders a single Mermaid diagram body (without ``` fences) into Unicode box art.
// Returns (rendered, true) on supported diagrams, or ("", false) to fall back to raw source.
func RenderMermaid(body string) (string, bool) {
	rawLines := strings.Split(body, "\n")
	var lines []string
	for _, l := range rawLines {
		t := strings.TrimSpace(l)
		if t == "" || strings.HasPrefix(t, "%%") {
			continue
		}
		lines = append(lines, t)
	}
	if len(lines) == 0 {
		return "", false
	}

	header := strings.ToLower(lines[0])
	switch {
	case strings.HasPrefix(header, "flowchart"), strings.HasPrefix(header, "graph"):
		dir := "TD"
		fields := strings.Fields(strings.ToUpper(lines[0]))
		if len(fields) >= 2 {
			dir = fields[1]
		}
		return renderFlowchart(dir, lines[1:])
	case strings.HasPrefix(header, "sequencediagram"):
		return renderSequence(lines[1:])
	default:
		return "", false
	}
}

func renderFlowchart(dir string, lines []string) (string, bool) {
	nodes := make(map[string]*mermaidNode)
	var order []string
	var edges []mermaidEdge

	ensureNode := func(tok string) string {
		n := parseNodeToken(tok)
		if n.id == "" {
			return ""
		}
		if existing, ok := nodes[n.id]; ok {
			if n.label != n.id {
				existing.label = n.label
			}
			if n.decision {
				existing.decision = true
			}
		} else {
			nodes[n.id] = &n
			order = append(order, n.id)
		}
		return n.id
	}

	for _, line := range lines {
		if strings.HasPrefix(strings.ToLower(line), "subgraph") || strings.EqualFold(line, "end") ||
			strings.HasPrefix(strings.ToLower(line), "style ") || strings.HasPrefix(strings.ToLower(line), "classdef ") {
			continue
		}
		if lhs, label, rhs, ok := splitEdge(line); ok {
			fromID := ensureNode(lhs)
			toID := ensureNode(rhs)
			if fromID != "" && toID != "" {
				edges = append(edges, mermaidEdge{from: fromID, to: toID, label: label})
			}
		} else {
			ensureNode(line)
		}
	}

	if len(order) == 0 {
		return "", false
	}

	var b strings.Builder
	if dir == "LR" || dir == "RL" {
		renderFlowchartLR(&b, nodes, order, edges)
	} else {
		renderFlowchartTD(&b, nodes, order, edges)
	}
	return strings.TrimRight(b.String(), "\n"), true
}

func renderFlowchartTD(b *strings.Builder, nodes map[string]*mermaidNode, order []string, edges []mermaidEdge) {
	// Group outgoing edges by source node for clean top-down rendering
	outEdges := make(map[string][]mermaidEdge)
	for _, e := range edges {
		outEdges[e.from] = append(outEdges[e.from], e)
	}

	// Render each node in discovery order followed by its outgoing connectors
	for idx, id := range order {
		n := nodes[id]
		boxLines := drawNodeBox(n)
		for _, bl := range boxLines {
			b.WriteString("  ")
			b.WriteString(bl)
			b.WriteByte('\n')
		}
		outs := outEdges[id]
		if len(outs) == 1 && idx+1 < len(order) && outs[0].to == order[idx+1] {
			mid := utf8.RuneCountInString(boxLines[0])/2 + 2
			pad := strings.Repeat(" ", max(mid, 2))
			if outs[0].label != "" {
				fmt.Fprintf(b, "%s│ %s\n", pad, outs[0].label)
			} else {
				fmt.Fprintf(b, "%s│\n", pad)
			}
			fmt.Fprintf(b, "%s▼\n", pad)
		} else if len(outs) > 0 {
			for _, e := range outs {
				target := nodes[e.to]
				lbl := target.label
				if e.label != "" {
					fmt.Fprintf(b, "    ├─[%s]──▶ %s\n", e.label, lbl)
				} else {
					fmt.Fprintf(b, "    ├──▶ %s\n", lbl)
				}
			}
		}
	}
}

func renderFlowchartLR(b *strings.Builder, nodes map[string]*mermaidNode, order []string, edges []mermaidEdge) {
	// Render linear chains horizontally (up to 4 boxes per row), else edge-per-line
	if len(edges) > 0 {
		for _, e := range edges {
			from := nodes[e.from]
			to := nodes[e.to]
			fBox := drawNodeBox(from)
			tBox := drawNodeBox(to)
			arrow := " ───▶ "
			if e.label != "" {
				arrow = fmt.Sprintf(" ─[%s]─▶ ", e.label)
			}
			blankArrow := strings.Repeat(" ", len([]rune(arrow)))
			fmt.Fprintf(b, "  %s%s%s\n", fBox[0], blankArrow, tBox[0])
			fmt.Fprintf(b, "  %s%s%s\n", fBox[1], arrow, tBox[1])
			fmt.Fprintf(b, "  %s%s%s\n", fBox[2], blankArrow, tBox[2])
		}
		return
	}
	for _, id := range order {
		for _, l := range drawNodeBox(nodes[id]) {
			b.WriteString("  ")
			b.WriteString(l)
			b.WriteByte('\n')
		}
	}
}

func drawNodeBox(n *mermaidNode) [3]string {
	lbl := n.label
	if runes := []rune(lbl); len(runes) > 40 {
		lbl = string(runes[:37]) + "..."
	}
	w := utf8.RuneCountInString(lbl) + 2
	if n.decision {
		top := "╭" + strings.Repeat("─", w) + "╮"
		mid := "◇ " + lbl + " ◇"
		bot := "╰" + strings.Repeat("─", w) + "╯"
		// Align borders with mid width
		padW := len([]rune(mid)) - 2
		top = "╭" + strings.Repeat("─", padW) + "╮"
		bot = "╰" + strings.Repeat("─", padW) + "╯"
		return [3]string{top, mid, bot}
	}
	top := "┌" + strings.Repeat("─", w) + "┐"
	mid := "│ " + lbl + " │"
	bot := "└" + strings.Repeat("─", w) + "┘"
	return [3]string{top, mid, bot}
}

func parseNodeToken(tok string) mermaidNode {
	tok = strings.TrimSpace(strings.TrimSuffix(tok, ";"))
	if tok == "" {
		return mermaidNode{}
	}
	// Match id[label], id(label), id{label}, id["label"]
	for _, pair := range [][2]byte{{'[', ']'}, {'(', ')'}, {'{', '}'}} {
		openIdx := strings.IndexByte(tok, pair[0])
		closeIdx := strings.LastIndexByte(tok, pair[1])
		if openIdx > 0 && closeIdx > openIdx {
			id := strings.TrimSpace(tok[:openIdx])
			lbl := strings.TrimSpace(tok[openIdx+1 : closeIdx])
			// Strip nested brackets like ([...]) or ((...)) or quotes "..."
			lbl = strings.Trim(lbl, `"'()[]`)
			return mermaidNode{
				id:       id,
				label:    lbl,
				decision: pair[0] == '{',
			}
		}
	}
	return mermaidNode{id: tok, label: tok}
}

func splitEdge(line string) (lhs, label, rhs string, ok bool) {
	// Check labeled arrow syntax: A -->|label| B
	for _, arrow := range []string{"-->", "==>", "-.->", "---"} {
		idx := strings.Index(line, arrow)
		if idx <= 0 {
			continue
		}
		lhs = strings.TrimSpace(line[:idx])
		rest := strings.TrimSpace(line[idx+len(arrow):])
		if strings.HasPrefix(rest, "|") {
			if end := strings.IndexByte(rest[1:], '|'); end >= 0 {
				label = strings.TrimSpace(rest[1 : 1+end])
				rhs = strings.TrimSpace(rest[2+end:])
				return lhs, label, rhs, rhs != ""
			}
		}
		return lhs, "", rest, rest != ""
	}
	return "", "", "", false
}

type seqMsg struct {
	from   string
	to     string
	text   string
	dashed bool
}

func renderSequence(lines []string) (string, bool) {
	var participants []string
	labels := make(map[string]string)
	addPart := func(id, lbl string) {
		if _, ok := labels[id]; !ok {
			participants = append(participants, id)
			if lbl == "" {
				lbl = id
			}
			labels[id] = lbl
		} else if lbl != "" && lbl != id {
			labels[id] = lbl
		}
	}

	var msgs []seqMsg
	for _, line := range lines {
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "participant ") || strings.HasPrefix(lower, "actor ") {
			rest := strings.TrimSpace(line[strings.IndexByte(line, ' ')+1:])
			if asIdx := strings.Index(strings.ToLower(rest), " as "); asIdx > 0 {
				addPart(strings.TrimSpace(rest[:asIdx]), strings.TrimSpace(rest[asIdx+4:]))
			} else {
				addPart(rest, rest)
			}
			continue
		}
		// Match arrows: -->>, ->>, -->, ->
		for _, arr := range []struct {
			tok    string
			dashed bool
		}{{"-->>", true}, {"->>", false}, {"-->", true}, {"->", false}} {
			if idx := strings.Index(line, arr.tok); idx > 0 {
				from := strings.TrimSpace(line[:idx])
				rest := line[idx+len(arr.tok):]
				to, msg := rest, ""
				if colon := strings.IndexByte(rest, ':'); colon >= 0 {
					to = strings.TrimSpace(rest[:colon])
					msg = strings.TrimSpace(rest[colon+1:])
				} else {
					to = strings.TrimSpace(rest)
				}
				if from != "" && to != "" {
					addPart(from, from)
					addPart(to, to)
					msgs = append(msgs, seqMsg{from: from, to: to, text: msg, dashed: arr.dashed})
				}
				break
			}
		}
	}

	if len(participants) == 0 {
		return "", false
	}

	const colW = 20
	posOf := make(map[string]int, len(participants))
	for i, id := range participants {
		posOf[id] = i
	}

	var b strings.Builder
	// Participant header boxes
	var topRow, midRow, botRow strings.Builder
	for _, id := range participants {
		lbl := labels[id]
		if len(lbl) > colW-4 {
			lbl = lbl[:colW-7] + "..."
		}
		bw := len([]rune(lbl)) + 2
		padR := max(colW-(bw+2), 1)
		padStr := strings.Repeat(" ", padR)
		bar := strings.Repeat("─", bw)
		topRow.WriteString("┌")
		topRow.WriteString(bar)
		topRow.WriteString("┐")
		topRow.WriteString(padStr)
		midRow.WriteString("│ ")
		midRow.WriteString(lbl)
		midRow.WriteString(" │")
		midRow.WriteString(padStr)
		botRow.WriteString("└")
		botRow.WriteString(bar)
		botRow.WriteString("┘")
		botRow.WriteString(padStr)
	}
	b.WriteString("  ")
	b.WriteString(strings.TrimRight(topRow.String(), " "))
	b.WriteByte('\n')
	b.WriteString("  ")
	b.WriteString(strings.TrimRight(midRow.String(), " "))
	b.WriteByte('\n')
	b.WriteString("  ")
	b.WriteString(strings.TrimRight(botRow.String(), " "))
	b.WriteByte('\n')

	totalW := len(participants) * colW
	center := func(idx int) int { return idx*colW + 4 }

	makeLifeline := func() []rune {
		row := make([]rune, totalW)
		for i := range row {
			row[i] = ' '
		}
		for i := range participants {
			c := center(i)
			if c < len(row) {
				row[c] = '│'
			}
		}
		return row
	}

	for _, m := range msgs {
		fi, ti := posOf[m.from], posOf[m.to]
		fc, tc := center(fi), center(ti)

		// Message label row
		if m.text != "" {
			lblRow := makeLifeline()
			start := min(fc, tc) + 2
			for i, r := range []rune(m.text) {
				if start+i < len(lblRow) {
					lblRow[start+i] = r
				}
			}
			b.WriteString("  ")
			b.WriteString(strings.TrimRight(string(lblRow), " "))
			b.WriteByte('\n')
		}

		// Arrow row
		arrRow := makeLifeline()
		ch := '─'
		if m.dashed {
			ch = '┄'
		}
		if fc < tc {
			for x := fc + 1; x < tc-1 && x < len(arrRow); x++ {
				arrRow[x] = ch
			}
			if tc-1 < len(arrRow) {
				arrRow[tc-1] = '▶'
			}
		} else if fc > tc {
			for x := tc + 2; x < fc && x < len(arrRow); x++ {
				arrRow[x] = ch
			}
			if tc+1 < len(arrRow) {
				arrRow[tc+1] = '◀'
			}
		}
		b.WriteString("  ")
		b.WriteString(strings.TrimRight(string(arrRow), " "))
		b.WriteByte('\n')
	}

	// Trailing lifeline
	b.WriteString("  ")
	b.WriteString(strings.TrimRight(string(makeLifeline()), " "))
	b.WriteByte('\n')
	return strings.TrimRight(b.String(), "\n"), true
}
