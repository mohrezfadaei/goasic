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
