package tools

import "testing"

const curve = `{
  "timeCurve" : [
    {"cups": "ES0000000000000001AB", "date": "2026/01/01", "time": "00:00", "consumptionKWh": 9.9, "surplusEnergyKWh": 9.9, "generationEnergyKWh": 9.9, "selfConsumptionEnergyKWh": 9.9},
    {"cups": "ES0000000000000001AB", "date": "2026/01/01", "time": "01:00", "consumptionKWh": 0.1, "surplusEnergyKWh": 0.0, "generationEnergyKWh": null, "selfConsumptionEnergyKWh": null},
    {"cups": "ES0000000000000001AB", "date": "2026/01/01", "time": "24:00", "consumptionKWh": 0.2, "surplusEnergyKWh": 0.0, "generationEnergyKWh": null, "selfConsumptionEnergyKWh": null},
    {"cups": "ES0000000000000001AB", "date": "2026/01/02", "time": "01:00", "consumptionKWh": 1.5, "surplusEnergyKWh": 0.25, "generationEnergyKWh": 2.0, "selfConsumptionEnergyKWh": null},
    {"cups": "ES0000000000000001AB", "date": "2026/01/02", "time": "02:00", "consumptionKWh": null, "surplusEnergyKWh": null, "generationEnergyKWh": null, "selfConsumptionEnergyKWh": null}
  ],
  "distributorError" : [ {"distributorCode": "6", "errorCode": "2"} ]
}`

func TestSummarize(t *testing.T) {
	for g, want := range map[granularity]string{
		"day": `{"granularity":"day","totals":[` +
			`{"period":"2026/01/01","hours":2,"consumptionKWh":0.3,"surplusEnergyKWh":0,"generationEnergyKWh":null,"selfConsumptionEnergyKWh":null},` +
			`{"period":"2026/01/02","hours":1,"consumptionKWh":1.5,"surplusEnergyKWh":0.25,"generationEnergyKWh":2,"selfConsumptionEnergyKWh":null}],` +
			`"distributorError":[{"distributorCode":"6","errorCode":"2"}]}`,
		"month": `{"granularity":"month","totals":[` +
			`{"period":"2026/01","hours":3,"consumptionKWh":1.8,"surplusEnergyKWh":0.25,"generationEnergyKWh":2,"selfConsumptionEnergyKWh":null}],` +
			`"distributorError":[{"distributorCode":"6","errorCode":"2"}]}`,
	} {
		got, err := summarize([]byte(curve), g)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Errorf("%s:\n got %s\nwant %s", g, got, want)
		}
	}
}

func TestSummarizeEmptyCurve(t *testing.T) {
	got, err := summarize([]byte(`{"timeCurve":[],"distributorError":[]}`), "day")
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"granularity":"day","totals":[],"distributorError":[]}`; string(got) != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestSummarizeRejectsNonJSON(t *testing.T) {
	if _, err := summarize([]byte("<html>"), "day"); err == nil {
		t.Fatal("summarize accepted a non-JSON body")
	}
}
