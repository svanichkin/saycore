package contacts

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// A birthday is kept as "YYYY-MM-DD", or "--MM-DD" with no year (vCard 4's
// way; Contacts writes no year as the year 1604, X-APPLE-OMIT-YEAR).

// omitYear is the year Contacts writes for a birthday without one.
const omitYear = "1604"

// ParseBirthday reads a birthday as typed ("ДД.ММ.ГГГГ", "ДД.ММ") or as a
// card has it ("YYYY-MM-DD", "YYYYMMDD", "--MM-DD", "--MMDD"): Say's form,
// "" for none; an impossible date is an error.
func ParseBirthday(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	year, month, day := "", "", ""
	switch {
	case strings.Contains(s, "."):
		parts := strings.Split(s, ".")
		if len(parts) < 2 || len(parts) > 3 {
			return "", fmt.Errorf("birthday %q: DD.MM.YYYY or DD.MM", s)
		}
		day, month = parts[0], parts[1]
		if len(parts) == 3 && parts[2] != "" {
			year = parts[2]
		}
	case strings.HasPrefix(s, "--"):
		md := strings.ReplaceAll(s[2:], "-", "")
		if len(md) != 4 {
			return "", fmt.Errorf("birthday %q", s)
		}
		month, day = md[:2], md[2:]
	default:
		ymd := strings.ReplaceAll(s, "-", "")
		if i := strings.IndexByte(ymd, 'T'); i >= 0 {
			ymd = ymd[:i] // a time after it: the day is what counts
		}
		if len(ymd) != 8 {
			return "", fmt.Errorf("birthday %q", s)
		}
		year, month, day = ymd[:4], ymd[4:6], ymd[6:]
		if year == omitYear {
			year = ""
		}
	}
	d, err1 := strconv.Atoi(day)
	m, err2 := strconv.Atoi(month)
	if err1 != nil || err2 != nil || m < 1 || m > 12 || d < 1 {
		return "", fmt.Errorf("birthday %q", s)
	}
	y := 2000 // a leap year: 29 February is a birthday without a year too
	if year != "" {
		var err error
		if y, err = strconv.Atoi(year); err != nil || y < 1 || y > 9999 {
			return "", fmt.Errorf("birthday %q", s)
		}
	}
	if time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC).Day() != d {
		return "", fmt.Errorf("birthday %q: no such day", s)
	}
	if year == "" {
		return fmt.Sprintf("--%02d-%02d", m, d), nil
	}
	return fmt.Sprintf("%04d-%02d-%02d", y, m, d), nil
}

// BirthdayShown is a birthday as typed ("ДД.ММ.ГГГГ", "ДД.ММ"; "" none).
func BirthdayShown(b string) string {
	if strings.HasPrefix(b, "--") && len(b) == 7 {
		return b[5:] + "." + b[2:4]
	}
	if len(b) == 10 {
		return b[8:] + "." + b[5:7] + "." + b[:4]
	}
	return ""
}

// readBirthday is the card's birthday in Say's form ("" none or unread).
func readBirthday(c *card) string {
	for _, p := range c.props {
		if p.name != "BDAY" {
			continue
		}
		v := unescape(p.value)
		if p.param("X-APPLE-OMIT-YEAR") != "" && len(v) >= 4 && v[:4] == p.param("X-APPLE-OMIT-YEAR") {
			v = omitYear + v[4:]
		}
		b, err := ParseBirthday(v)
		if err != nil {
			return ""
		}
		return b
	}
	return ""
}

// writeBirthday writes it on the card (vCard 3.0: no year as Contacts
// writes it, the year 1604 and X-APPLE-OMIT-YEAR).
func writeBirthday(c *card, b string) {
	c.drop(func(p prop) bool { return p.name == "BDAY" })
	switch {
	case b == "":
	case strings.HasPrefix(b, "--"):
		c.props = append(c.props, prop{name: "BDAY", params: ";X-APPLE-OMIT-YEAR=" + omitYear, value: omitYear + b[1:]})
	default:
		c.props = append(c.props, prop{name: "BDAY", params: ";VALUE=date", value: b})
	}
}
