#!/usr/bin/env bash
# Main gate's displaced ci.yml integration lanes, with the same selectors.
set -euo pipefail
lane=${1:?usage: ci-test-integration.sh integration-storage|integration-clickhouse|integration}
run=$(scripts/ci-forge.sh test begin)
mkdir -p "$run/$lane"
case $lane in
  integration-storage)
    scripts/ci-forge.sh test capture --run "$run" --lane "$lane" -- \
      scripts/ci-go-test.sh -race -tags=integration -json -covermode=atomic -coverprofile="$run/$lane/cover.out" -timeout=5m ./internal/storage
    ;;
  integration-clickhouse)
    scripts/ci-forge.sh test capture --run "$run" --lane "$lane" -- \
      scripts/ci-go-test.sh -tags=integration -json -coverprofile="$run/$lane/cover.out" -timeout=20m ./pkg/obsquery ./pkg/alerting
    ;;
  integration)
    KUBEBUILDER_ASSETS="$(go run sigs.k8s.io/controller-runtime/tools/setup-envtest@v0.25.2 use -p path 1.37.0)"
    export KUBEBUILDER_ASSETS
    export RUN_CLICKSTACK_CONTRACT=1
    scripts/ci-forge.sh test capture --run "$run" --lane "$lane" -- \
      scripts/ci-go-test.sh -tags=integration -json -coverprofile="$run/$lane/cover.out" -timeout=25m \
      -run '^(TestServiceDockerBuild_ReproducibleImageID|TestSmoke_UploadedJWKSLogsInToARealOpenBao|TestSmoke_WriterPathAgainstARealOpenBao|TestDBSquash_FromDSN_AdoptsTheGooseDatabaseItWasCutFrom|TestDBSquash_BaselineAndTheNextMigrationApplyInOneMigratekitRun|TestDBSquash_TheDatabaseItsHistoryBuiltAdoptsTheBaseline|TestDBSquash_IsByteForByteReproducible|TestGeneratedProjectDeliversTelemetryToClickStack|TestDockerfile_ProductionLoadLocation|TestScaffoldedMinIOReconcilesAnonymousAccess|TestWhyRoundTripsThroughInstancesAndEvents|TestMigrateAddsTheWhyColumnToAnOlderSchema|TestS3AgainstMinIO|TestConcurrentRunsBehindASessionModePgBouncer|TestConcurrentRunsOverCreateIndexConcurrentlyBehindASessionModePgBouncer|TestSlowSkipsInTheIntegrationLane|TestObsCheckJudgesFromADeclaredPrometheus)$' \
      ./internal/cli ./internal/templates ./pkg/alerting/pgstore ./pkg/blobstore ./pkg/migratekit ./pkg/testkit
    ;;
  *) echo "unknown integration lane: $lane" >&2; exit 2 ;;
esac
