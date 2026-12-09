package tools

import "testing"

const threeDays = `{
  "timeCurve" : [
    {"date": "2026/01/30", "time": "24:00", "consumptionKWh": 0.1},
    {"date": "2026/01/31", "time": "01:00", "consumptionKWh": 0.2},
    {"date": "2026/02/01", "time": "01:00", "consumptionKWh": 0.3}
  ],
  "distributorError" : [ ]
}`

func TestFilterDays(t *testing.T) {
	const (
		d30 = `{"date": "2026/01/30", "time": "24:00", "consumptionKWh": 0.1}`
		d31 = `{"date": "2026/01/31", "time": "01:00", "consumptionKWh": 0.2}`
		d01 = `{"date": "2026/02/01", "time": "01:00", "consumptionKWh": 0.3}`
	)
	compact := func(rows string) string {
		return string(compactJSON([]byte(`{"distributorError":[],"timeCurve":[` + rows + `]}`)))
	}
	for _, c := range []struct {
		first, last day
		want        string
	}{
		{"", "", string(compactJSON([]byte(threeDays)))},
		{"2026/01/31", "", compact(d31 + "," + d01)},
		{"", "2026/01/31", compact(d30 + "," + d31)},
		{"2026/01/31", "2026/01/31", compact(d31)},
		{"2026/03/01", "", compact("")},
	} {
		got, err := filterDays([]byte(threeDays), c.first, c.last)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != c.want {
			t.Errorf("filterDays(%q, %q):\n got %s\nwant %s", c.first, c.last, got, c.want)
		}
	}
}

func TestFilterDaysKeepsTextUnescaped(t *testing.T) {
	got, err := filterDays([]byte(`{"timeCurve":[{"date":"2026/01/01","obtainMethod":"A & <B>"}]}`), "2026/01/01", "")
	if err != nil || string(got) != `{"timeCurve":[{"date":"2026/01/01","obtainMethod":"A & <B>"}]}` {
		t.Fatalf("got %s, %v; want &, < and > as sent", got, err)
	}
}

func TestCheckDays(t *testing.T) {
	for _, c := range []struct {
		first, last day
		ok          bool
	}{
		{"", "", true},
		{"2026/01/01", "2026/02/28", true},
		{"2026/02/10", "2026/02/10", true},
		{"2026/02/10", "2026/02/01", false}, // reversed
		{"2025/12/31", "", false},           // before startDate's month
		{"", "2026/03/01", false},           // after endDate's month
	} {
		if err := checkDays(c.first, c.last, "2026/01", "2026/02"); (err == nil) != c.ok {
			t.Errorf("checkDays(%q, %q) = %v, want ok=%v", c.first, c.last, err, c.ok)
		}
	}
}

func TestFilterDaysLeavesOtherAnswersAlone(t *testing.T) {
	got, err := filterDays([]byte(`{ "reactiveEnergy" : null }`), "2026/01/01", "")
	if err != nil || string(got) != `{"reactiveEnergy":null}` {
		t.Fatalf("got %s, %v; want the body compacted and otherwise unchanged", got, err)
	}
	if _, err := filterDays([]byte("<html>"), "2026/01/01", ""); err == nil {
		t.Fatal("filterDays accepted a non-JSON body")
	}
}
