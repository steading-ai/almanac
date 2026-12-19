//! Repository scope applies at admission, restart, and delivery, not only to fresh webhooks.
use almanac::effect::{AttestState, Forge, Item, Planned, Sweep, Tracker};
use almanac::patch::Patch;
use almanac::prelude::*;
use almanac::runtime::{BUDGET_WINDOW, Envelope, Ingest, Origin, Outcome, Runtime};
use almanac::store::{Budget, Claim, ClaimRequest, EntryStatus, MemoryStore, Store};
use almanac::testing::{FakeForge, FakeTracker};
use futures::future::BoxFuture;
use serde_json::{Value, json};
use std::sync::Arc;
use std::sync::atomic::{AtomicUsize, Ordering};
use time::OffsetDateTime;

const ALLOWED: &str = "example/allowed";
const OTHER: &str = "example/other";

observed! { pub struct Probe { pub repo: Slug } }
impl Event for Probe {
    const KIND: &'static str = "test.probe";
    fn parse(p: &Payload<'_>) -> Result<Self, Malformed> {
        Ok(Self {
            repo: p.field("/repository/full_name")?,
        })
    }
}

#[workflow(on = Probe, key = "{repo}", intent = "Observe a repository", may = [Await], runs_per_hour = 100, decide = waiting)]
async fn observe(cx: &Cx, _event: &Probe) -> Result<(), Halt> {
    cx.get::<AtomicUsize>()?.fetch_add(1, Ordering::SeqCst);
    Ok(())
}
fn waiting(_: &()) -> Vec<Effect> {
    vec![Effect::Await { until: "changed" }]
}

fn allowed() -> Vec<Slug> {
    vec![ALLOWED.parse().unwrap()]
}

fn event(repo: Option<&str>, origin: Origin) -> Envelope {
    Envelope {
        source: "test".into(),
        delivery_id: format!("{repo:?}:{origin:?}"),
        kind: "test.probe".into(),
        depth: 0,
        origin,
        payload: repo.map_or(json!({}), |name| json!({"repository": {"full_name": name}})),
    }
}

fn runtime(repos: Option<Vec<Slug>>, store: Arc<dyn Store>, calls: Arc<AtomicUsize>) -> Runtime {
    Runtime::new(
        vec![Box::new(Observe)],
        Providers::new().repositories(repos).provide(calls),
    )
    .with_store(store)
}

#[tokio::test]
async fn admission_requires_an_exact_repository_for_every_origin() {
    for origin in [Origin::Webhook, Origin::Scan, Origin::Simulated] {
        let calls = Arc::new(AtomicUsize::new(0));
        let rt = runtime(
            Some(allowed()),
            Arc::new(MemoryStore::default()),
            calls.clone(),
        );
        for repo in [Some(OTHER), Some("example/Allowed"), Some("bad repo"), None] {
            assert_eq!(
                rt.ingest(event(repo, origin)).await.unwrap(),
                Ingest::Rejected
            );
        }
        assert_eq!(
            rt.ingest(event(Some(ALLOWED), origin)).await.unwrap(),
            Ingest::Queued
        );
        assert_eq!(rt.drain().await.unwrap().len(), 1);
        assert_eq!(calls.load(Ordering::SeqCst), 1);
    }
    let calls = Arc::new(AtomicUsize::new(0));
    let rt = runtime(None, Arc::new(MemoryStore::default()), calls.clone());
    assert_eq!(
        rt.ingest(event(Some(OTHER), Origin::Webhook))
            .await
            .unwrap(),
        Ingest::Queued
    );
    rt.drain().await.unwrap();
    assert_eq!(calls.load(Ordering::SeqCst), 1);
}

#[tokio::test]
async fn config_cannot_widen_a_scope_declared_by_the_binary() {
    for configured in [
        None,
        Some(vec![ALLOWED.parse().unwrap(), OTHER.parse().unwrap()]),
    ] {
        let rt = Runtime::new(
            vec![Box::new(Observe)],
            Providers::new()
                .provide(Arc::new(AtomicUsize::new(0)))
                .repositories(Some(allowed()))
                .repositories(configured),
        );
        assert_eq!(
            rt.ingest(event(Some(OTHER), Origin::Webhook))
                .await
                .unwrap(),
            Ingest::Rejected
        );
        assert_eq!(
            rt.ingest(event(Some(ALLOWED), Origin::Webhook))
                .await
                .unwrap(),
            Ingest::Queued
        );
    }
    let disjoint = Runtime::new(
        vec![Box::new(Observe)],
        Providers::new()
            .provide(Arc::new(AtomicUsize::new(0)))
            .repositories(Some(allowed()))
            .repositories(Some(vec![OTHER.parse().unwrap()])),
    );
    for repo in [ALLOWED, OTHER] {
        assert_eq!(
            disjoint
                .ingest(event(Some(repo), Origin::Webhook))
                .await
                .unwrap(),
            Ingest::Rejected
        );
    }
    let unscoped = Runtime::new(vec![], Providers::new());
    assert_eq!(
        unscoped.ingest(event(None, Origin::Webhook)).await.unwrap(),
        Ingest::Unrouted
    );
}

#[tokio::test]
async fn recovered_and_replayed_runs_use_the_current_scope() {
    for (repo, permitted) in [(ALLOWED, true), (OTHER, false)] {
        let store = Arc::new(MemoryStore::default());
        let calls = Arc::new(AtomicUsize::new(0));
        let before = runtime(None, store.clone(), calls.clone());
        before
            .ingest(event(Some(repo), Origin::Webhook))
            .await
            .unwrap();
        let budgets = [Budget {
            workflow: "observe",
            limit: 100,
        }];
        let Claim::Run(interrupted) = store
            .claim(ClaimRequest {
                budgets: &budgets,
                repos: None,
                overall: None,
                window: BUDGET_WINDOW,
                now: OffsetDateTime::now_utc(),
            })
            .await
            .unwrap()
        else {
            panic!("expected a queued run")
        };
        let after = runtime(Some(allowed()), store, calls.clone());
        assert_eq!(after.recover().await.unwrap(), 1);
        let recovered = after.drain().await.unwrap();
        assert_eq!(recovered.len(), usize::from(permitted));
        if permitted {
            assert!(matches!(recovered[0], Outcome::Ran { .. }));
        }
        let replayed = after.replay(&interrupted.id).await.unwrap();
        assert_eq!(matches!(replayed, Outcome::Ran { .. }), permitted);
        assert_eq!(matches!(replayed, Outcome::Stopped { .. }), !permitted);
        assert_eq!(calls.load(Ordering::SeqCst), if permitted { 2 } else { 0 });
    }
}

#[workflow(on = Probe, key = "{repo}", intent = "Hold a repository", may = [Attest], runs_per_hour = 100, decide = no_effects)]
async fn holder(cx: &Cx, _event: &Probe) -> Result<(), Halt> {
    let target = cx.get::<Slug>()?;
    cx.hold("test/hold", &target, &"a".repeat(40).parse()?)
        .await?;
    Ok(())
}
fn no_effects(_: &()) -> Vec<Effect> {
    vec![]
}

#[tokio::test]
async fn holds_check_the_repository_even_when_replaying_a_recorded_hold() {
    for target in [ALLOWED, OTHER] {
        let store = Arc::new(MemoryStore::default());
        let forge = Arc::new(FakeForge::default());
        let providers = || {
            Providers::new()
                .provide::<dyn Forge>(forge.clone())
                .provide(Arc::new(target.parse::<Slug>().unwrap()))
        };
        let before = Runtime::new(vec![Box::new(Holder)], providers())
            .with_store(store.clone())
            .in_mode(Mode::Live);
        before
            .ingest(event(Some(ALLOWED), Origin::Webhook))
            .await
            .unwrap();
        let original = before.drain().await.unwrap();
        let Outcome::Ran { run_id, .. } = &original[0] else {
            panic!("{original:?}")
        };
        assert_eq!(forge.calls.lock().unwrap().len(), 1);
        let scoped = Runtime::new(
            vec![Box::new(Holder)],
            providers().repositories(Some(allowed())),
        )
        .with_store(store)
        .in_mode(Mode::Live);
        let replayed = scoped.replay(run_id).await.unwrap();
        assert_eq!(matches!(replayed, Outcome::Ran { .. }), target == ALLOWED);
        assert_eq!(forge.calls.lock().unwrap().len(), 1);
        scoped
            .ingest(event(Some(ALLOWED), Origin::Scan))
            .await
            .unwrap();
        let fresh = scoped.drain().await.unwrap();
        assert_eq!(matches!(fresh[0], Outcome::Ran { .. }), target == ALLOWED);
        assert_eq!(
            forge.calls.lock().unwrap().len(),
            if target == ALLOWED { 2 } else { 1 }
        );
    }
}

fn effects(repo: &str) -> Vec<Planned> {
    let repo: Slug = repo.parse().unwrap();
    vec![
        Planned::Attest {
            context: "test".into(),
            state: AttestState::Pending,
            repo: repo.clone(),
            sha: "a".repeat(40).parse().unwrap(),
        },
        Planned::Push {
            repo: repo.clone(),
            pull: 1,
            branch: "renovate/example".parse().unwrap(),
            message: "test".into(),
            hold: None,
            base: "a".repeat(40).parse().unwrap(),
            patch: Untrusted::new(Patch {
                changes: vec![],
                diff: String::new(),
                answer: Value::Null,
                usage: Value::Null,
            }),
        },
        Planned::File {
            title: "work".into(),
            target: repo.clone(),
            body: Untrusted::new(String::new()),
        },
        Planned::Ask {
            question: "help".into(),
            target: repo.clone(),
            pull: None,
            body: Untrusted::new(String::new()),
        },
        Planned::Resolve {
            target: repo,
            item: Item::Named("123".parse().unwrap()),
            evidence: "checks passed".into(),
        },
        Planned::Await {
            until: "changed".into(),
        },
    ]
}

#[tokio::test]
async fn pending_effects_check_every_target_before_calling_a_provider() {
    for (repos, expected) in [(None, 0), (Some(allowed()), 5)] {
        let store = Arc::new(MemoryStore::default());
        for repo in [ALLOWED, OTHER] {
            for (i, effect) in effects(repo).into_iter().enumerate() {
                store
                    .note(
                        &format!("{repo}:{i}"),
                        serde_json::to_value(effect).unwrap(),
                        EntryStatus::Pending,
                    )
                    .await
                    .unwrap();
            }
        }
        let forge = Arc::new(FakeForge::default());
        let tracker = Arc::new(FakeTracker::default());
        let rt = Runtime::new(
            vec![],
            Providers::new()
                .repositories(repos)
                .provide::<dyn Forge>(forge.clone())
                .provide::<dyn Tracker>(tracker.clone()),
        )
        .with_store(store);
        let deliveries = rt.deliver().await.unwrap();
        assert_eq!(deliveries.len(), 12);
        assert_eq!(
            deliveries.iter().filter(|d| d.error.is_some()).count(),
            expected
        );
        let targets = if expected == 0 { 2 } else { 1 };
        assert_eq!(forge.calls.lock().unwrap().len(), targets * 2);
        assert_eq!(tracker.calls.lock().unwrap().len(), targets * 3);
        for delivery in deliveries.iter().filter(|d| d.error.is_some()) {
            assert!(
                delivery
                    .error
                    .as_ref()
                    .unwrap()
                    .contains("outside the configured scope")
            );
        }
    }
}

#[tokio::test]
async fn pending_effects_from_excluded_runs_cannot_write_even_to_allowed_targets() {
    let store = Arc::new(MemoryStore::default());
    let calls = Arc::new(AtomicUsize::new(0));
    runtime(None, store.clone(), calls)
        .ingest(event(Some(OTHER), Origin::Webhook))
        .await
        .unwrap();
    let budgets = [Budget {
        workflow: "observe",
        limit: 100,
    }];
    let Claim::Run(run) = store
        .claim(ClaimRequest {
            budgets: &budgets,
            repos: None,
            overall: None,
            window: BUDGET_WINDOW,
            now: OffsetDateTime::now_utc(),
        })
        .await
        .unwrap()
    else {
        panic!("expected a queued run")
    };
    store
        .release(
            &run.id,
            &[],
            effects(ALLOWED)
                .into_iter()
                .map(|effect| serde_json::to_value(effect).unwrap())
                .collect(),
            EntryStatus::Pending,
        )
        .await
        .unwrap();
    let forge = Arc::new(FakeForge::default());
    let tracker = Arc::new(FakeTracker::default());
    let rt = Runtime::new(
        vec![],
        Providers::new()
            .repositories(Some(allowed()))
            .provide::<dyn Forge>(forge.clone())
            .provide::<dyn Tracker>(tracker.clone()),
    )
    .with_store(store);
    let deliveries = rt.deliver().await.unwrap();
    assert_eq!(deliveries.len(), 6);
    assert!(deliveries.iter().all(|delivery| delivery.error.is_some()));
    assert!(forge.calls.lock().unwrap().is_empty());
    assert!(tracker.calls.lock().unwrap().is_empty());
}

#[tokio::test]
async fn resolving_filed_work_checks_scope_before_looking_up_the_original_run() {
    let store = Arc::new(MemoryStore::default());
    let effect = Planned::Resolve {
        target: OTHER.parse().unwrap(),
        item: Item::Filed { key: "old".into() },
        evidence: "checks passed".into(),
    };
    store
        .note(
            "old:0",
            serde_json::to_value(effect).unwrap(),
            EntryStatus::Pending,
        )
        .await
        .unwrap();
    let rt = Runtime::new(
        vec![],
        Providers::new()
            .repositories(Some(allowed()))
            .provide::<dyn Tracker>(Arc::new(FakeTracker::default())),
    )
    .with_store(store);
    let deliveries = rt.deliver().await.unwrap();
    assert!(
        deliveries[0]
            .error
            .as_ref()
            .unwrap()
            .contains("outside the configured scope")
    );
}

#[derive(Default)]
struct CountingSweep(AtomicUsize);
impl Sweep for CountingSweep {
    fn sweep(&self) -> BoxFuture<'_, Result<usize, StepError>> {
        Box::pin(async {
            self.0.fetch_add(1, Ordering::SeqCst);
            Ok(0)
        })
    }
}

#[tokio::test]
async fn scoped_ticks_skip_the_installation_wide_sweep_and_backfill_cannot_widen_scope() {
    for (repos, expected) in [(None, 1), (Some(allowed()), 0)] {
        let sweep = Arc::new(CountingSweep::default());
        let rt = Runtime::new(
            vec![],
            Providers::new()
                .repositories(repos)
                .provide::<dyn Sweep>(sweep.clone()),
        );
        assert!(rt.tick().await.unwrap().is_some());
        assert_eq!(sweep.0.load(Ordering::SeqCst), expected);
        assert_eq!(
            rt.backfill(Some(&OTHER.parse().unwrap())).await.is_err(),
            expected == 0
        );
        assert!(rt.backfill(Some(&ALLOWED.parse().unwrap())).await.is_ok());
    }
}
