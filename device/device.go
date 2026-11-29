// Package device holds static hardware metadata — models, makes, and
// firmware types — porting pyasic's pyasic/device.
package device

// Identity describes firmware and hardware reported by a miner. Make and Model
// come from the hardware type the firmware reports, or from an API that only one
// manufacturer implements. MAC and Hostname are copied only when reported.
// Optional fields are empty when the firmware omits them.
type Identity struct {
	Firmware   string `json:"firmware"`
	Version    string `json:"version"`
	APIVersion string `json:"api_version"`
	Make       string `json:"make,omitempty"`
	Model      string `json:"model,omitempty"`
	MAC        string `json:"mac,omitempty"`
	Hostname   string `json:"hostname,omitempty"`
}
