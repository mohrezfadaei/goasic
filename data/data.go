// Package data holds the normalized miner data shape returned by every
// miner implementation, porting pyasic's pyasic/data.
package data

// Summary contains normalized miner-wide monitoring data. Nil fields indicate
// metrics that the firmware did not report; pointers to zero indicate a reported
// zero. Hashrates are always expressed in hashes per second.
type Summary struct {
	UptimeSeconds      *uint64  `json:"uptime_seconds,omitempty"`
	AverageHashrateHPS *float64 `json:"average_hashrate_hps,omitempty"`
	AcceptedShares     *uint64  `json:"accepted_shares,omitempty"`
	RejectedShares     *uint64  `json:"rejected_shares,omitempty"`
	HardwareErrors     *uint64  `json:"hardware_errors,omitempty"`
}

// Pool describes a configured mining pool and its reported share counters.
// Optional counters and priority are nil when the firmware omits them.
type Pool struct {
	ID             uint32  `json:"id"`
	URL            string  `json:"url"`
	User           string  `json:"user"`
	Status         string  `json:"status"`
	Priority       *uint32 `json:"priority,omitempty"`
	AcceptedShares *uint64 `json:"accepted_shares,omitempty"`
	RejectedShares *uint64 `json:"rejected_shares,omitempty"`
}
