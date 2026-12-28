package bf2142

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// replyFlag is set in the header word of every server packet; the rest is
// the server's own sequence number, never the client's (fesl.md#wire-format).
const replyFlag uint32 = 0x80000000

// fields is a parsed body: key=value lines in order, the first key wins. A
// line without '=' is a key with an empty value; trailing NULs are dropped.
type fields struct{ keys, values []string }

func parse(body string) fields {
	s := strings.TrimPrefix(strings.TrimRight(body, "\x00"), "=")
	var f fields
	seen := map[string]struct{}{}
	for line := range strings.SplitSeq(s, "\n") {
		if line == "" {
			continue
		}
		k, v, _ := strings.Cut(line, "=")
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		f.keys = append(f.keys, k)
		f.values = append(f.values, v)
	}
	return f
}

func (f fields) get(key string) (string, bool) {
	for i, k := range f.keys {
		if k == key {
			return f.values[i], true
		}
	}
	return "", false
}

func (f fields) value(key string) string { v, _ := f.get(key); return v }
func (f fields) has(key string) bool     { _, ok := f.get(key); return ok }
func (f fields) int(key string) int      { return atoi(f.value(key)) }

// atoi is C's atoi, as upstream read numbers: optional spaces and sign, then
// digits up to the first other character; values clamp to 32 bits.
func atoi(s string) int {
	s = strings.TrimLeft(s, " \t\n\v\f\r")
	neg := false
	if s != "" && (s[0] == '-' || s[0] == '+') {
		neg = s[0] == '-'
		s = s[1:]
	}
	n := int64(0)
	for i := 0; i < len(s) && s[i] >= '0' && s[i] <= '9'; i++ {
		n = min(n*10+int64(s[i]-'0'), 1<<31)
	}
	if neg {
		n = -n
	}
	return int(max(min(n, 1<<31-1), -1<<31))
}

// builder writes key=value lines in order.
type builder struct{ b strings.Builder }

func (b *builder) add(key string, value any) *builder {
	b.b.WriteString(key)
	b.b.WriteByte('=')
	fmt.Fprint(&b.b, value)
	b.b.WriteByte('\n')
	return b
}

func (b *builder) quoted(key, value string) *builder { return b.add(key, `"`+value+`"`) }

func (b *builder) String() string { return b.b.String() }

// urlEncode is curl_easy_escape: every byte except A-Z a-z 0-9 - . _ ~
// becomes %XX in upper-case hex.
func urlEncode(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '.' || c == '_' || c == '~' {
			b.WriteByte(c)
		} else {
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&15])
		}
	}
	return b.String()
}

// urlDecode is curl_easy_unescape: %XX sequences decode, '+' stays.
func urlDecode(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) && isHex(s[i+1]) && isHex(s[i+2]) {
			v, _ := strconv.ParseUint(s[i+1:i+3], 16, 8)
			b.WriteByte(byte(v))
			i += 2
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

// formatTime is strftime's "%h-%e-%g %T %Z" (upstream FESL_DATE_FORMAT):
// "May- 1-08 08:30:52 UTC". %g is the ISO week-based year's last two digits.
func formatTime(t time.Time, zone string) string {
	year, _ := t.ISOWeek()
	return fmt.Sprintf("%s-%2d-%02d %s %s", t.Format("Jan"), t.Day(), year%100, t.Format("15:04:05"), zone)
}

// backslashPairs reads a sealed login's \k\v\k\v...; the first key wins.
func backslashPairs(s string) map[string]string {
	parts := strings.Split(strings.TrimPrefix(s, `\`), `\`)
	out := map[string]string{}
	for i := 0; i < len(parts); i += 2 {
		if _, dup := out[parts[i]]; dup || parts[i] == "" {
			continue
		}
		if i+1 < len(parts) {
			out[parts[i]] = parts[i+1]
		} else {
			out[parts[i]] = ""
		}
	}
	return out
}
