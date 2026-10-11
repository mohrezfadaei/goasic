// Package device holds static hardware metadata — models, makes, and
// firmware types — porting pyasic's pyasic/device.
package device

// Identity describes firmware reported by a miner. It does not infer a hardware
// model or manufacturer from the firmware name.
type Identity struct {
	Firmware   string `json:"firmware"`
	Version    string `json:"version"`
	APIVersion string `json:"api_version"`
}
