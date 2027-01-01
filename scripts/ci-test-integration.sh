#!/usr/bin/env bash
# Main gate's displaced ci.yml integration lanes, with the same selectors.
set -euo pipefail
lane=${1:?usage: ci-test-integration.sh integration-storage|integration-clickhouse|integration}
run=$(scripts/ci-forge.sh test begin)
mkdir -p "$run/$lane"
# QUARANTINE, as in scripts/ci-test-shard.sh: skip what ci/quarantine/ names.
# -tags=integration runs a package's untagged tests too (./internal/storage's
# unit tests among them), so a quarantined unit test would run here unskipped.
skip=()
if q=$(scripts/ci-quarantine-skip.sh) && [[ -n "$q" ]]; then
  skip=(-skip "$q")
  echo "skipping quarantined tests: $q"
fi
case $lane in
  integration-storage)
    # 15m, not ci.yml's 5m: the gate host's Docker daemon is shared with the
    # other lanes, and under their load one `docker run` can take two minutes
    # (the package took 289s passing at 79fc49df32ae, and hit 5m at 142de9bc4e20).
    scripts/ci-forge.sh test capture --run "$run" --lane "$lane" -- \
      scripts/ci-go-test.sh -race -tags=integration -json -covermode=atomic -coverprofile="$run/$lane/cover.out" -timeout=15m ${skip[@]+"${skip[@]}"} ./internal/storage
    ;;
  integration-clickhouse)
    # -count=1: a replayed pass starts no container, so it says nothing about
    # the ClickHouse this run would get.
    scripts/ci-forge.sh test capture --run "$run" --lane "$lane" -- \
      scripts/ci-go-test.sh -tags=integration -count=1 -json -coverprofile="$run/$lane/cover.out" -timeout=20m ${skip[@]+"${skip[@]}"} ./pkg/obsquery ./pkg/alerting ./internal/obsdash ./pkg/obsbuiltin
    ;;
  integration)
    KUBEBUILDER_ASSETS="$(go run sigs.k8s.io/controller-runtime/tools/setup-envtest@v0.25.2 use -p path 1.37.0)"
    export KUBEBUILDER_ASSETS
    export RUN_CLICKSTACK_CONTRACT=1
    scripts/ci-forge.sh test capture --run "$run" --lane "$lane" -- \
      scripts/ci-go-test.sh -tags=integration -json -coverprofile="$run/$lane/cover.out" -timeout=25m ${skip[@]+"${skip[@]}"} \
      -run '^(TestServiceDockerBuild_ReproducibleImageID|TestSmoke_UploadedJWKSLogsInToARealOpenBao|TestSmoke_WriterPathAgainstARealOpenBao|TestProjectImportSupabase_EndToEnd|TestDBSquash_FromDSN_AdoptsTheGooseDatabaseItWasCutFrom|TestDBSquash_BaselineAndTheNextMigrationApplyInOneMigratekitRun|TestDBSquash_TheDatabaseItsHistoryBuiltAdoptsTheBaseline|TestDBSquash_IsByteForByteReproducible|TestGeneratedProjectDeliversTelemetryToClickStack|TestClickstackLoopFindsTheRunningSupervisor|TestDockerfile_ProductionLoadLocation|TestProfilePGOEdgesFromExporterRows|TestProfilePGOEdgesMatchGoPreprofile|TestScaffoldedMinIOReconcilesAnonymousAccess|TestWhyRoundTripsThroughInstancesAndEvents|TestMigrateAddsTheWhyColumnToAnOlderSchema|TestS3AgainstMinIO|TestConcurrentRunsBehindASessionModePgBouncer|TestConcurrentRunsOverCreateIndexConcurrentlyBehindASessionModePgBouncer|TestARunCutInAnIndexDropBehindASessionModePgBouncerIsFinishedByTheNext|TestAKilledMigratorBehindASessionModePgBouncerNeedsNoRepair|TestSlowSkipsInTheIntegrationLane|TestObsCheckJudgesFromADeclaredPrometheus|TestRunDeploy_DeclaredSecretChecksNeedNoSecretRead)$' \
      ./internal/cli ./internal/templates ./pkg/alerting/pgstore ./pkg/blobstore ./pkg/migratekit ./pkg/testkit
    ;;
  *) echo "unknown integration lane: $lane" >&2; exit 2 ;;
esac
