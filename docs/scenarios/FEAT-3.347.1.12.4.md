# Stage only the two sealed lease files

When the host stages a read-only review lease, it copies exactly
`attestation.json` and `evidence.json`. A lease directory with any other file
is refused before the stage directory is created, so the extra file never
reaches the guest. The guest also refuses a copy with extra entries; staging
refuses it first.

The test `TestReadonlyLeaseRefusesAnExtraFileBeforeStaging` holds this.
Before it, the staging tests covered a non-regular entry but not an extra
regular file.
