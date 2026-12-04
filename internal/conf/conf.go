package conf

import (
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strings"

	"github.com/nahojkap/khaos/internal/store"
)

// Conf is the settings in a khaos.conf.
type Conf struct {
	scalars map[string]string
	arrays  map[string][]string
}

// DefaultStateDir is STATE_DIR when khaos.conf leaves it out.
const DefaultStateDir = "/etc/khaos"

// Load reads a khaos.conf. A file that isn't there is an empty Conf, as for the scripts.
func Load(path string) (*Conf, error) {
	data, err := store.Read(path)
	if errors.Is(err, fs.ErrNotExist) {
		return &Conf{}, nil
	}
	if err != nil {
		return nil, err
	}
	c, err := Parse(string(data))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// Scalar is a setting's value, and whether it's set. An array's is its first element,
// as bash's $NAME is.
func (c *Conf) Scalar(key string) (string, bool) {
	if v, ok := c.scalars[key]; ok {
		return v, true
	}
	if a, ok := c.arrays[key]; ok {
		if len(a) == 0 {
			return "", true
		}
		return a[0], true
	}
	return "", false
}

// Array is an array setting's elements, and whether it's set. A scalar is an array of one.
func (c *Conf) Array(key string) ([]string, bool) {
	if a, ok := c.arrays[key]; ok {
		return append([]string(nil), a...), true
	}
	if v, ok := c.scalars[key]; ok {
		return []string{v}, true
	}
	return nil, false
}

// StateDir is STATE_DIR: an absolute path, DefaultStateDir if it isn't set.
func (c *Conf) StateDir() (string, error) {
	v, ok := c.Scalar("STATE_DIR")
	if !ok || v == "" {
		return DefaultStateDir, nil
	}
	if !strings.HasPrefix(v, "/") {
		return "", fmt.Errorf("STATE_DIR=%s isn't an absolute path", v)
	}
	return v, nil
}

var nameRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Parse reads the text of a khaos.conf.
func Parse(text string) (*Conf, error) {
	c := &Conf{scalars: map[string]string{}, arrays: map[string][]string{}}
	p := &parser{s: text, line: 1}
	for {
		p.blanks(true)
		if p.done() {
			return c, nil
		}
		line := p.line
		key, ok := p.name()
		add := ok && p.take('+') // NAME+=…: appended, as bash does
		if !ok || !p.take('=') || !nameRE.MatchString(key) {
			return nil, fmt.Errorf("line %d: not an assignment (NAME=VALUE)", line)
		}
		if p.take('(') {
			var items []string
			for {
				p.blanks(true)
				if p.done() {
					return nil, fmt.Errorf("line %d: %s=( isn't closed", line, key)
				}
				if p.take(')') {
					break
				}
				w, err := p.word()
				if err != nil {
					return nil, fmt.Errorf("line %d: %w", p.line, err)
				}
				items = append(items, w)
			}
			c.setArray(key, items, add)
		} else {
			w, err := p.word()
			if err != nil {
				return nil, fmt.Errorf("line %d: %w", p.line, err)
			}
			c.setScalar(key, w, add)
		}
		// the rest of the line: blanks, maybe a comment
		p.blanks(false)
		switch {
		case p.take('\n'):
			p.line++
		case !p.done():
			return nil, fmt.Errorf("line %d: more than one assignment, or a command, after %s=", p.line, key)
		}
	}
}

// setArray is NAME=( items ), or with add NAME+=( items ): a scalar becomes the array's
// first element.
func (c *Conf) setArray(key string, items []string, add bool) {
	if add {
		if v, ok := c.scalars[key]; ok {
			items = append([]string{v}, items...)
		} else {
			items = append(c.arrays[key], items...)
		}
	}
	delete(c.scalars, key)
	c.arrays[key] = items
}

// setScalar is NAME=w, or with add NAME+=w: appended to the value, or to an array's
// first element.
func (c *Conf) setScalar(key, w string, add bool) {
	if a, ok := c.arrays[key]; ok && add {
		if len(a) == 0 {
			a = []string{""}
		}
		a[0] += w
		c.arrays[key] = a
		return
	}
	if add {
		w = c.scalars[key] + w
	}
	delete(c.arrays, key)
	c.scalars[key] = w
}

type parser struct {
	s    string
	i    int
	line int
}

func (p *parser) done() bool { return p.i >= len(p.s) }

func (p *parser) take(b byte) bool {
	if !p.done() && p.s[p.i] == b {
		p.i++
		return true
	}
	return false
}

// blanks skips spaces, tabs and a comment; newlines too if nl.
func (p *parser) blanks(nl bool) {
	for !p.done() {
		switch c := p.s[p.i]; {
		case c == ' ' || c == '\t' || c == '\r':
			p.i++
		case c == '\n' && nl:
			p.i++
			p.line++
		case c == '#':
			for !p.done() && p.s[p.i] != '\n' {
				p.i++
			}
		default:
			return
		}
	}
}

func (p *parser) name() (string, bool) {
	j := p.i
	for j < len(p.s) && (p.s[j] == '_' || p.s[j] >= 'A' && p.s[j] <= 'Z' || p.s[j] >= 'a' && p.s[j] <= 'z' || j > p.i && p.s[j] >= '0' && p.s[j] <= '9') {
		j++
	}
	n := p.s[p.i:j]
	p.i = j
	return n, n != ""
}

// word is one shell word made of plain characters and quoted strings, without expansions.
// It ends at a blank, a newline, ')' or the end.
func (p *parser) word() (string, error) {
	var b strings.Builder
	for !p.done() {
		c := p.s[p.i]
		switch {
		case c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == ')':
			return b.String(), nil
		case c == '\'':
			end := strings.IndexByte(p.s[p.i+1:], '\'')
			if end < 0 {
				return "", errors.New("a ' isn't closed")
			}
			s := p.s[p.i+1 : p.i+1+end]
			p.line += strings.Count(s, "\n")
			b.WriteString(s)
			p.i += end + 2
		case c == '"':
			p.i++
			for {
				if p.done() {
					return "", errors.New(`a " isn't closed`)
				}
				d := p.s[p.i]
				p.i++
				if d == '"' {
					break
				}
				switch d {
				case '$', '`':
					return "", fmt.Errorf("%c: expansions aren't read here, only plain values", d)
				case '\\':
					if p.done() {
						return "", errors.New(`a " isn't closed`)
					}
					e := p.s[p.i]
					p.i++
					switch e {
					case '"', '\\', '$', '`':
						b.WriteByte(e)
					case '\n':
						p.line++
					default:
						b.WriteByte('\\')
						b.WriteByte(e)
					}
					continue
				case '\n':
					p.line++
				}
				b.WriteByte(d)
			}
		case c == '\\':
			if p.i+1 >= len(p.s) || p.s[p.i+1] == '\n' {
				return "", errors.New(`a \ at the end of a line isn't read here`)
			}
			b.WriteByte(p.s[p.i+1])
			p.i += 2
		case strings.IndexByte("$`;&|<>(", c) >= 0:
			return "", fmt.Errorf("%c: only plain values are read here, no expansions or commands", c)
		default:
			b.WriteByte(c)
			p.i++
		}
	}
	return b.String(), nil
}
