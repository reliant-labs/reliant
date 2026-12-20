// Package mleval judges a model release's eval results: the candidate's and
// the baseline's per-item results on the same eval set become a verdict per
// scope (the aggregate and every declared segment) and metric, and one overall
// verdict (docs/proposals/ml-mvp.md §2.5, decision 51).
//
// It is pure (stdlib only, no I/O beyond the io.Reader it parses), so `forge
// ml eval check` and any other reader reach the same verdict from the same
// files.
//
// # Method: a paired t interval
//
// Both results score the SAME items (same eval-set digest), so the comparison
// is paired: per item i, Δ_i = candidate_i − baseline_i, and the effect is the
// mean of Δ with a two-sided Student t interval at the suite's confidence,
// mean(Δ) ± t_{(1+c)/2, n−1} · sd(Δ)/√n. Pairing removes the between-item
// variance (hard items are hard for both models), which is most of the
// variance in an eval set, so the interval is far tighter than comparing two
// independent proportions — pkg/experimentstats's Newcombe interval answers
// that unpaired question, which is why it is not reused here.
//
// The t interval over a paired bootstrap: it is closed form and exactly
// reproducible with no seed to pin, it needs no resampling (a 5,000-item set
// with 10,000 resamples per scope per metric is real CPU in a CI step), and
// by the central limit theorem mean(Δ) is close to normal at the sample sizes
// a segment's min_samples asks for, even for 0/1 metrics. The cost is
// coverage at very small n with skewed Δ, which min_samples exists to rule out:
// a scope below it is "not proven", never judged.
//
// # The verdict
//
// For a higher-is-better metric a scope REGRESSED when the drop is both real
// and large: the interval's upper bound is below zero (the drop exceeds the
// interval) AND −mean(Δ) exceeds max_regression. A lower-is-better metric is
// the mirror. Anything else with enough samples passed. A scope with fewer
// than min_samples paired items is NOT PROVEN. Overall: any regressed scope
// regresses the verdict; otherwise any not-proven scope makes it not proven;
// otherwise it passed. Results on different eval-set digests, or with items
// present on one side only, are not proven as a whole: the comparison is no
// longer paired on the same set.
//
//forge:exclude-contract: pure judging and parsing over results and datasets the caller reads; the exported methods are accessors on those values (Header.Subject, Dataset.Segments), and nothing substitutes the package, so there is no service for a contract to describe
package mleval
