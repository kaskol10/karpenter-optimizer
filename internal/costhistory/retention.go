package costhistory

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/common/model"
)

const day = 24 * time.Hour

// DefaultRetention is a year and a bit, to compare a month with last year's.
var DefaultRetention = Retention{Age: 400 * day}

// Retention is how long days are kept, like Prometheus: until they are older
// than Age or all of them take more than Bytes, whichever is first. Whole days
// go, the oldest first, and never today.
type Retention struct {
	Age   time.Duration
	Bytes int64 // 0 is no limit
}

var sizeText = regexp.MustCompile(`^([0-9]+)([KMGTP]?)(I?B)$`)

// ParseRetention reads an age such as 4d, 2w or 1y6w and a size such as 500MB
// or 50GB, both as Prometheus writes them. Empty or 0 is the default age and no
// limit of size. What it cannot read keeps the default too, with an error:
// better a day too many than one that cannot come back.
func ParseRetention(age, size string) (Retention, error) {
	r := DefaultRetention
	var wrong []string
	if age = strings.TrimSpace(age); age != "" {
		if d, err := model.ParseDuration(age); err != nil {
			wrong = append(wrong, fmt.Sprintf("%q is not a time such as 4d, 2w or 1y", age))
		} else if d > 0 {
			r.Age = time.Duration(d)
		}
	}
	if size = strings.ToUpper(strings.TrimSpace(size)); size != "" && size != "0" {
		if n, ok := parseSize(size); ok {
			r.Bytes = n
		} else {
			wrong = append(wrong, fmt.Sprintf("%q is not a size such as 500MB or 50GB", size))
		}
	}
	if len(wrong) > 0 {
		return r, fmt.Errorf("%s", strings.Join(wrong, "; "))
	}
	return r, nil
}

// parseSize counts 1 KB as 1024 bytes, as Prometheus does.
func parseSize(size string) (int64, bool) {
	m := sizeText.FindStringSubmatch(size)
	if m == nil {
		return 0, false
	}
	n, err := strconv.ParseInt(m[1], 10, 64)
	shift := 0
	if m[2] != "" {
		shift = 10 * (strings.Index("KMGTP", m[2]) + 1)
	}
	if err != nil || n > math.MaxInt64>>shift {
		return 0, false
	}
	return n << shift, true
}

// Days is the age in days, rounded up.
func (r Retention) Days() int { return int(math.Ceil(r.Age.Hours() / 24)) }

func (r Retention) String() string {
	if r.Bytes > 0 {
		return fmt.Sprintf("%s or %d bytes, whichever is first", model.Duration(r.Age), r.Bytes)
	}
	return model.Duration(r.Age).String()
}

// firstDay is the oldest day that Age keeps.
func (r Retention) firstDay(now time.Time) string {
	return now.UTC().Add(-r.Age).Format(DayLayout)
}

// rowBytes is about what a row takes in Postgres with its place in the index,
// besides its texts, which are in both. The size of the table is no measure:
// it does not shrink when rows are deleted, so each look would delete more.
const rowBytes = 100

func (r Row) bytes() int64 {
	return rowBytes + 2*int64(len(r.Kind)+len(r.Namespace)+len(r.Name))
}
