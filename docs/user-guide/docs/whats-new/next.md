# Next (unreleased)

## Before you upgrade

- **Oracle Enterprise no longer collects Active Session History (ASH) by default.** `v$active_session_history` belongs to the separately licensed Oracle Diagnostics Pack; ASH collection is now off unless you set `diagnostics_pack: true`, and even then it runs only when the database's `CONTROL_MANAGEMENT_PACK_ACCESS` enables the pack. Load-profile (`awr.*`, from `v$sysmetric`), RAC and Data Guard metrics are unchanged and need no pack.
