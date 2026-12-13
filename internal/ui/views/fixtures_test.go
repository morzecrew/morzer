package views_test

import "github.com/morzecrew/morzer/internal/ui/uitest"

// The fixtures every rendering test runs against are the reports in uitest,
// which the console's tests draw too (RFC 0083 T4).

func from(reports []uitest.Report) []fixture {
	out := make([]fixture, 0, len(reports))
	for _, r := range reports {
		out = append(out, fixture{name: r.Name, value: r.Value, fields: r.Fields, verbatim: r.Verbatim})
	}
	return out
}

func statusFixtures() []fixture  { return from(uitest.StatusReports()) }
func listFixtures() []fixture    { return from(uitest.ListReports()) }
func calloutFixtures() []fixture { return from(uitest.CalloutReports()) }
func doctorFixtures() []fixture  { return from(uitest.DoctorReports()) }
func machineFixtures() []fixture { return from(uitest.MachineReports()) }
func inspectFixtures() []fixture { return from(uitest.InspectReports()) }
