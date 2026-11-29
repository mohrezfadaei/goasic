# CGMiner reply fixtures

These synthetic replies follow the field names and units in CGMiner's
[API documentation](https://github.com/ckolivas/cgminer/blob/master/API-README)
and [command implementations](https://github.com/ckolivas/cgminer/blob/master/api.c).
They were not captured from physical mining hardware.

- `version.json`: firmware identity and API version.
- `summary.json`: MHS average hashrate, zero hardware errors, and an accepted
  share counter larger than the exact integer range of a float64.
- `pools.json`: active and disabled pools with noncontiguous pool IDs.

Extra fields exercise compatibility with unrecognized firmware metrics.
Addresses and worker names are placeholders.

The `bmminer-*` and `whatsminer-*` fixtures were captured from unmodified
[UpstreamData ASIC simulator](https://github.com/UpstreamData/asic_simulator)
RPC handlers at commit `2ec84a17727d1ea966314d8c742be9313c58c9f7`.
Timestamps and uptime were fixed for reproducible tests. The Antminer fixtures
exercise BMMiner identity, the Antminer hardware type, and GHS hashrates;
Whatsminer fixtures exercise scalar status envelopes, command fallback, the
`devdetails` model, and aggregation of three boards. They are
simulated responses, not captures from physical miners.
