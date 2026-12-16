package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"charm.land/lipgloss/v2/table"
	"github.com/charmbracelet/colorprofile"
)

// member is one key of a JSON object, which text output keeps in order.
type member struct {
	key   string
	value any
}

type object []member

func (o object) get(key string) (any, bool) {
	for _, m := range o {
		if m.key == key {
			return m.value, true
		}
	}
	return nil, false
}

var (
	keyStyle    = lipgloss.NewStyle().Bold(true)
	headerStyle = lipgloss.NewStyle().Bold(true).PaddingRight(2)
	cellStyle   = lipgloss.NewStyle().PaddingRight(2)
)

// printText renders a result for people: its items as a table, everything
// else as keys and values. The layout is not a contract.
func (a *app) printText(result any) error {
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	value, err := decodeOrdered(decoder)
	if err != nil {
		return err
	}
	var b strings.Builder
	if obj, ok := value.(object); ok {
		renderObject(&b, obj)
	} else {
		b.WriteString(scalar(value) + "\n")
	}
	_, err = io.WriteString(colorprofile.NewWriter(a.env.Stdout, a.environ()), b.String())
	return err
}

// environ is what color detection reads from the environment.
func (a *app) environ() []string {
	var env []string
	for _, key := range []string{"TERM", "COLORTERM", "NO_COLOR", "CLICOLOR", "CLICOLOR_FORCE"} {
		if value := a.env.Getenv(key); value != "" {
			env = append(env, key+"="+value)
		}
	}
	return env
}

func decodeOrdered(decoder *json.Decoder) (any, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return token, nil
	}
	if delim == '[' {
		list := []any{}
		for decoder.More() {
			value, err := decodeOrdered(decoder)
			if err != nil {
				return nil, err
			}
			list = append(list, value)
		}
		_, err = decoder.Token()
		return list, err
	}
	obj := object{}
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		value, err := decodeOrdered(decoder)
		if err != nil {
			return nil, err
		}
		obj = append(obj, member{key.(string), value})
	}
	_, err = decoder.Token()
	return obj, err
}

func renderObject(b *strings.Builder, obj object) {
	items, ok := obj.get("items")
	list, isList := items.([]any)
	if !ok || !isList {
		renderMembers(b, obj, 0)
		return
	}
	if len(list) == 0 {
		b.WriteString("No items.\n")
	} else {
		renderTable(b, list)
	}
	var rest object
	for _, m := range obj {
		if m.key != "items" {
			rest = append(rest, m)
		}
	}
	if len(rest) > 0 {
		b.WriteString("\n")
		renderMembers(b, rest, 0)
	}
}

func renderMembers(b *strings.Builder, obj object, indent int) {
	pad := strings.Repeat(" ", indent)
	for _, m := range obj {
		label := pad + keyStyle.Render(m.key+":")
		switch v := m.value.(type) {
		case object:
			b.WriteString(label + "\n")
			renderMembers(b, v, indent+2)
		case []any:
			renderList(b, label, v, indent)
		case string:
			if strings.Contains(v, "\n") {
				b.WriteString(label + "\n" + v + "\n")
			} else {
				b.WriteString(label + " " + v + "\n")
			}
		default:
			b.WriteString(label + " " + scalar(v) + "\n")
		}
	}
}

// renderList writes a list of scalars on one line and a list of objects as
// a block per object, each marked with a dash.
func renderList(b *strings.Builder, label string, list []any, indent int) {
	var words, blocks []string
	for _, value := range list {
		obj, ok := value.(object)
		if !ok {
			words = append(words, scalar(value))
			continue
		}
		var item strings.Builder
		renderMembers(&item, obj, indent+4)
		blocks = append(blocks, strings.Repeat(" ", indent+2)+"- "+strings.TrimPrefix(item.String(), strings.Repeat(" ", indent+4)))
	}
	switch {
	case len(blocks) > 0:
		b.WriteString(label + "\n" + strings.Join(blocks, ""))
	case len(words) > 0:
		b.WriteString(label + " " + strings.Join(words, ", ") + "\n")
	default:
		b.WriteString(label + " none\n")
	}
}

// renderTable lays out a list of objects, one column per scalar field, with
// small nested objects flattened into "parent.child" columns.
func renderTable(b *strings.Builder, list []any) {
	var columns []string
	rows := make([]map[string]string, len(list))
	for i, value := range list {
		rows[i] = map[string]string{}
		obj, _ := value.(object)
		flatten(obj, "", rows[i], &columns)
	}
	headers := make([]string, len(columns))
	for i, c := range columns {
		headers[i] = strings.ToUpper(c)
	}
	t := table.New().Border(lipgloss.HiddenBorder()).BorderTop(false).BorderBottom(false).
		BorderLeft(false).BorderRight(false).BorderColumn(false).BorderHeader(false).
		Headers(headers...).
		StyleFunc(func(row, _ int) lipgloss.Style {
			if row == table.HeaderRow {
				return headerStyle
			}
			return cellStyle
		})
	for _, row := range rows {
		cells := make([]string, len(columns))
		for i, c := range columns {
			cells[i] = row[c]
		}
		t.Row(cells...)
	}
	b.WriteString(t.String() + "\n")
}

func flatten(obj object, prefix string, row map[string]string, columns *[]string) {
	for _, m := range obj {
		name := prefix + m.key
		switch v := m.value.(type) {
		case object:
			if prefix == "" {
				flatten(v, name+".", row, columns)
			}
			continue
		case []any:
			var words []string
			for _, value := range v {
				if _, nested := value.(object); nested {
					words = []string{fmt.Sprintf("%d items", len(v))}
					break
				}
				words = append(words, scalar(value))
			}
			row[name] = strings.Join(words, ", ")
		default:
			row[name] = scalar(v)
		}
		if !slices.Contains(*columns, name) {
			*columns = append(*columns, name)
		}
	}
}

func scalar(value any) string {
	switch v := value.(type) {
	case nil:
		return "-"
	case string:
		return v
	default:
		return fmt.Sprint(v)
	}
}
