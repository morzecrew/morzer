package tasksched

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/morzecrew/morzer/internal/adapters/supervisor/calendar"
)

// namespace is Task Scheduler's, and version the schema a Windows 10 1809 host
// reads (RFC 0079 decision 40).
const (
	namespace = "http://schemas.microsoft.com/windows/2004/02/mit/task"
	version   = "1.4"
)

// task is the part of a task's definition this adapter writes, and reads back:
// Task Scheduler stores fields of its own beside them (the principal's logon
// type, a URI), which parsing leaves out, so a stored task rendered again
// compares with what Units renders by these alone (p4#6).
type task struct {
	XMLName     xml.Name  `xml:"http://schemas.microsoft.com/windows/2004/02/mit/task Task"`
	Version     string    `xml:"version,attr"`
	Description string    `xml:"RegistrationInfo>Description"`
	Triggers    triggers  `xml:"Triggers"`
	Principal   principal `xml:"Principals>Principal"`
	Settings    settings  `xml:"Settings"`
	Actions     actions   `xml:"Actions"`
}

type triggers struct {
	Boot     *struct{}         `xml:"BootTrigger"`
	Time     *timeTrigger      `xml:"TimeTrigger"`
	Calendar []calendarTrigger `xml:"CalendarTrigger"`
}

type repetition struct {
	Interval string `xml:"Interval"`
	Duration string `xml:"Duration,omitempty"`
}

type timeTrigger struct {
	Repetition    repetition `xml:"Repetition"`
	StartBoundary string     `xml:"StartBoundary"`
}

type calendarTrigger struct {
	Repetition       *repetition       `xml:"Repetition"`
	StartBoundary    string            `xml:"StartBoundary"`
	ByDay            *byDay            `xml:"ScheduleByDay"`
	ByWeek           *byWeek           `xml:"ScheduleByWeek"`
	ByMonth          *byMonth          `xml:"ScheduleByMonth"`
	ByMonthDayOfWeek *byMonthDayOfWeek `xml:"ScheduleByMonthDayOfWeek"`
}

type byDay struct {
	DaysInterval int `xml:"DaysInterval"`
}

type byWeek struct {
	WeeksInterval int   `xml:"WeeksInterval"`
	DaysOfWeek    names `xml:"DaysOfWeek"`
}

type byMonth struct {
	DaysOfMonth []int `xml:"DaysOfMonth>Day"`
	Months      names `xml:"Months"`
}

type byMonthDayOfWeek struct {
	Weeks      []string `xml:"Weeks>Week"`
	DaysOfWeek names    `xml:"DaysOfWeek"`
	Months     names    `xml:"Months"`
}

// names is a list of empty elements, <Monday/> or <January/>, as Task
// Scheduler names days and months.
type names struct {
	Items []named `xml:",any"`
}

type named struct {
	XMLName xml.Name
}

type principal struct {
	ID       string `xml:"id,attr"`
	UserID   string `xml:"UserId"`
	RunLevel string `xml:"RunLevel"`
}

// settings sets what differs from Task Scheduler's defaults: a task runs on
// batteries, and for as long as it takes, as no systemd or launchd job has a
// time limit. MultipleInstancesPolicy's default, IgnoreNew, keeps one run of a
// task at a time, and StartWhenAvailable's, false, leaves missed runs to the
// catch-up (decision 7). Enabled is the operator's, and only registration
// writes it.
type settings struct {
	DisallowStartIfOnBatteries string `xml:"DisallowStartIfOnBatteries"`
	StopIfGoingOnBatteries     string `xml:"StopIfGoingOnBatteries"`
	ExecutionTimeLimit         string `xml:"ExecutionTimeLimit"`
	Enabled                    string `xml:"Enabled,omitempty"`
}

type actions struct {
	Context   string `xml:"Context,attr"`
	Command   string `xml:"Exec>Command"`
	Arguments string `xml:"Exec>Arguments"`
}

// systemSID is the SYSTEM account every task runs as, at the highest run
// level (decision 7).
const systemSID = "S-1-5-18"

// newTask is a job's definition.
func newTask(description string, triggers triggers, argv []string) task {
	return task{
		Version:     version,
		Description: description,
		Triggers:    triggers,
		Principal:   principal{ID: "Author", UserID: systemSID, RunLevel: "HighestAvailable"},
		Settings:    settings{DisallowStartIfOnBatteries: "false", StopIfGoingOnBatteries: "false", ExecutionTimeLimit: "PT0S"},
		Actions:     actions{Context: "Author", Command: argv[0], Arguments: quoteArgs(argv[1:])},
	}
}

// render is a task's XML, as Units returns it and InstalledUnit reads it back:
// UTF-8 with no declaration.
func (t task) render() []byte {
	out, err := xml.MarshalIndent(t, "", "  ")
	if err != nil {
		panic(err) // a task of strings and ints always marshals
	}
	return append(out, '\n')
}

// parseTask reads a task's XML, UTF-16 as Task Scheduler stores it or UTF-8 as
// render writes it, and keeps the fields this adapter writes.
func parseTask(data []byte) (task, error) {
	text, err := decode(data)
	if err != nil {
		return task{}, err
	}
	dec := xml.NewDecoder(strings.NewReader(text))
	// Already decoded, whatever the declaration says.
	dec.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	var t task
	if err := dec.Decode(&t); err != nil {
		return task{}, err
	}
	t.XMLName = xml.Name{}
	t.Version = version
	for i := range t.Triggers.Calendar {
		c := &t.Triggers.Calendar[i]
		if c.ByWeek != nil {
			c.ByWeek.DaysOfWeek.clearSpace()
		}
		if c.ByMonth != nil {
			c.ByMonth.Months.clearSpace()
		}
		if c.ByMonthDayOfWeek != nil {
			c.ByMonthDayOfWeek.DaysOfWeek.clearSpace()
			c.ByMonthDayOfWeek.Months.clearSpace()
		}
	}
	return t, nil
}

// clearSpace drops the namespace parsing gave each name, which rendering would
// otherwise write on every one.
func (n *names) clearSpace() {
	for i := range n.Items {
		n.Items[i].XMLName.Space = ""
	}
}

// enabled reads Settings/Enabled, which is true when absent.
func (t task) enabled() bool {
	return !strings.EqualFold(strings.TrimSpace(t.Settings.Enabled), "false")
}

// registration is what schtasks /Create reads: the task with its enablement,
// as UTF-16 with a BOM, since schtasks refuses a UTF-8 declaration (p4#6).
func registration(contents []byte, enabled bool) ([]byte, error) {
	t, err := parseTask(contents)
	if err != nil {
		return nil, err
	}
	t.Settings.Enabled = fmt.Sprint(enabled)
	text := `<?xml version="1.0" encoding="UTF-16"?>` + "\n" + string(t.render())
	out := []byte{0xff, 0xfe}
	for _, u := range utf16.Encode([]rune(text)) {
		out = binary.LittleEndian.AppendUint16(out, u)
	}
	return out, nil
}

// decode reads UTF-16 with its BOM, little- or big-endian, or UTF-8 with or
// without one.
func decode(data []byte) (string, error) {
	switch {
	case bytes.HasPrefix(data, []byte{0xff, 0xfe}), bytes.HasPrefix(data, []byte{0xfe, 0xff}):
		if len(data)%2 != 0 {
			return "", fmt.Errorf("a UTF-16 task of %d bytes", len(data))
		}
		big := data[0] == 0xfe
		units := make([]uint16, 0, len(data)/2-1)
		for i := 2; i < len(data); i += 2 {
			if big {
				units = append(units, uint16(data[i])<<8|uint16(data[i+1]))
			} else {
				units = append(units, uint16(data[i])|uint16(data[i+1])<<8)
			}
		}
		return string(utf16.Decode(units)), nil
	default:
		return string(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})), nil
	}
}

// The names Task Scheduler gives the days, Sunday first as calendar numbers
// them, and the months, January first.
var (
	dayNames   = []string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"}
	monthNames = []string{"January", "February", "March", "April", "May", "June", "July",
		"August", "September", "October", "November", "December"}
)

func nameList(all []string, picked []int) names {
	var out names
	for _, i := range picked {
		out.Items = append(out.Items, named{XMLName: xml.Name{Local: all[i]}})
	}
	return out
}

// calendarTriggers are the triggers that start a job at each interval's
// fields: one each, by day, week, month or weekday of the month, a missing
// minute or hour a repetition of a minute or an hour over the day (p4#8). The
// boundary's date is in the past and carries no zone, so the times are the
// machine's own, as a systemd timer's are.
func calendarTriggers(intervals []calendar.Interval) []calendarTrigger {
	out := make([]calendarTrigger, 0, len(intervals))
	for _, i := range intervals {
		hour, hasHour := i[calendar.Hour]
		minute, hasMinute := i[calendar.Minute]
		c := calendarTrigger{StartBoundary: fmt.Sprintf("2000-01-01T%02d:%02d:00", hour, minute)}
		switch {
		case !hasMinute: // and so no hour: the grammar refuses an hour of every minute
			c.Repetition = &repetition{Interval: "PT1M", Duration: "P1D"}
		case !hasHour:
			c.Repetition = &repetition{Interval: "PT1H", Duration: "P1D"}
		}
		month, hasMonth := i[calendar.Month]
		allMonths := make([]int, 12)
		for m := range allMonths {
			allMonths[m] = m
		}
		monthsOf := allMonths
		if hasMonth {
			monthsOf = []int{month - 1}
		}
		day, hasDay := i[calendar.Day]
		weekday, hasWeekday := i[calendar.Weekday]
		switch {
		case hasWeekday && hasMonth:
			// Every week of the month: the fifth is reached only as the
			// last, which a month with four of that day has as its fourth.
			c.ByMonthDayOfWeek = &byMonthDayOfWeek{Weeks: []string{"1", "2", "3", "4", "Last"},
				DaysOfWeek: nameList(dayNames, []int{weekday}), Months: nameList(monthNames, monthsOf)}
		case hasWeekday:
			c.ByWeek = &byWeek{WeeksInterval: 1, DaysOfWeek: nameList(dayNames, []int{weekday})}
		case hasDay:
			c.ByMonth = &byMonth{DaysOfMonth: []int{day}, Months: nameList(monthNames, monthsOf)}
		case hasMonth:
			days := make([]int, 31)
			for d := range days {
				days[d] = d + 1
			}
			c.ByMonth = &byMonth{DaysOfMonth: days, Months: nameList(monthNames, monthsOf)}
		default:
			c.ByDay = &byDay{DaysInterval: 1}
		}
		out = append(out, c)
	}
	return out
}

// everyTrigger starts a job on an interval, from a boundary in the past, for
// as long as the task exists. Task Scheduler repeats at whole minutes, so the
// interval is rounded up to one, and is at least one (p4#8).
func everyTrigger(every time.Duration) *timeTrigger {
	return &timeTrigger{Repetition: repetition{Interval: fmt.Sprintf("PT%dM", repeatsEvery(every)/time.Minute)},
		StartBoundary: "2000-01-01T00:00:00"}
}

// repeatsEvery is an interval as its trigger repeats it: in whole minutes,
// rounded up.
func repeatsEvery(every time.Duration) time.Duration {
	return time.Duration(max(1, int((every+time.Minute-1)/time.Minute))) * time.Minute
}

// lastRepetition is the latest time at or before now an interval task's
// trigger fired: Task Scheduler counts the repetitions from its start
// boundary, in now's location.
func lastRepetition(every time.Duration, now time.Time) time.Time {
	start := time.Date(2000, time.January, 1, 0, 0, 0, 0, now.Location())
	n := repeatsEvery(every)
	return start.Add(now.Sub(start) / n * n)
}

// quoteArgs joins argv as the C runtime splits a command line, which is what
// Task Scheduler hands the process: an argument with a space, a tab or a quote
// is quoted, a quote within it escaped, and the backslashes before a quote
// doubled.
func quoteArgs(argv []string) string {
	out := make([]string, 0, len(argv))
	for _, a := range argv {
		if a != "" && !strings.ContainsAny(a, " \t\"") {
			out = append(out, a)
			continue
		}
		var b strings.Builder
		b.WriteByte('"')
		slashes := 0
		for _, r := range a {
			switch r {
			case '\\':
				slashes++
				continue
			case '"':
				b.WriteString(strings.Repeat(`\`, 2*slashes+1))
			default:
				b.WriteString(strings.Repeat(`\`, slashes))
			}
			slashes = 0
			b.WriteRune(r)
		}
		b.WriteString(strings.Repeat(`\`, 2*slashes))
		b.WriteByte('"')
		out = append(out, b.String())
	}
	return strings.Join(out, " ")
}
