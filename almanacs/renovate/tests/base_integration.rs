//! Bounded integration records target data and constructs the exact resolution without inference.
use almanac::prelude::*;
use almanac::runtime::{Envelope, Ingest, Origin, Outcome, Runtime};
use almanac::testing::{FakeForge, FakeTracker, ScriptedHarness};
use almanac_renovate::events::suite_payload;
use almanac_renovate::update::{Ages, Update};
use almanac_renovate::workflows::{
    base_integration,
    build_failures::{BuildFailures, ScanTarget},
};
use axum::{Json, extract::OriginalUri};
use base64::{Engine, engine::general_purpose::STANDARD};
use github::client::{Auth, GithubClient};
use serde_json::{Value, json};
use std::sync::Arc;

const H: &str = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa";
const B: &str = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb";
const O: &str = "cccccccccccccccccccccccccccccccccccccccc";
const TREE: &str = "dddddddddddddddddddddddddddddddddddddddd";
const OLD: &str = "image=old\nfeature=2@prior;\ngit=old\n";
const OURS: &str = "image=old\nfeature=4@selected;\ngit=old\n";
const TARGET: &str = "image=new\nfeature=2@new;\ngit=new\n";
const EXPECTED: &str = "image=new\nfeature=4@selected;\ngit=new\n";

async fn fixture(ours: &'static str, files: Value) -> (GithubClient, tokio::task::JoinHandle<()>) {
    let app = axum::Router::new().fallback(move |OriginalUri(uri): OriginalUri| {
        let files = files.clone();
        async move {
            let path = uri.path();
            let value = if path.ends_with("/pulls") {
                json!([{"number":1,"user":{"login":"renovate[bot]"}}])
            } else if path.ends_with("/check-suites") {
                json!({"check_suites":[{"status":"completed","conclusion":"failure"}]})
            } else if path.ends_with("/status") {
                json!({"statuses":[]})
            } else if path.ends_with("/pulls/1/files") {
                json!([{"filename":"container.json","patch":"-feature=2@prior;\n+feature=4@selected;"}])
            } else if path.ends_with("/pulls/1") {
                // Deliberately stale base.sha: target must come from its current ref.
                json!({"head":{"sha":H},"base":{"ref":"main","sha":O},"mergeable":false})
            } else if path.ends_with("/git/ref/heads/main") {
                json!({"object":{"sha":B}})
            } else if path.contains("/compare/") {
                json!({"merge_base_commit":{"sha":O},"files":files})
            } else if path.contains("/git/commits/") {
                let tree = if path.ends_with(B) { TREE } else if path.ends_with(H) { H } else { O };
                json!({"tree":{"sha":tree}})
            } else if path.contains("/git/trees/") {
                let blob = if path.ends_with(TREE) { B } else if path.ends_with(H) { H } else { O };
                json!({"truncated":false,"tree":[{"path":"container.json","mode":"100644","type":"blob","sha":blob}]})
            } else if path.contains("/git/blobs/") {
                let text = if path.ends_with(H) { ours } else if path.ends_with(B) { TARGET } else { OLD };
                json!({"encoding":"base64","content":STANDARD.encode(text)})
            } else {
                json!({})
            };
            Json(value)
        }
    });
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    (GithubClient::new(url, Auth::Token("fake".into())), server)
}

async fn prepared(
    ours: &'static str,
    files: Value,
) -> Result<base_integration::Preparation, StepError> {
    let (client, server) = fixture(ours, files).await;
    let result = base_integration::prepare(
        &client,
        &"owner/repo".parse().unwrap(),
        1,
        &H.parse().unwrap(),
    )
    .await;
    server.abort();
    result
}

#[tokio::test]
async fn target_tip_is_fresh_and_expected_resolution_preserves_unrelated_target_lines() {
    let prep = prepared(
        OURS,
        json!([{"filename":"container.json","status":"modified"}]),
    )
    .await
    .unwrap();
    assert_eq!(prep.base.to_string(), B);
    assert_eq!(prep.tree.to_string(), TREE);
    assert!(prep.expected.narrow(|text| text == EXPECTED));
}

struct Aged;

impl Ages for Aged {
    fn newest<'a>(
        &'a self,
        _: &'a Untrusted<Update>,
    ) -> BoxFuture<'a, Result<Published, StepError>> {
        Box::pin(async {
            Ok(Published::At(
                time::OffsetDateTime::now_utc() - time::Duration::days(4),
            ))
        })
    }
}

#[tokio::test]
async fn supported_integration_pushes_exact_resolution_without_calling_a_model() {
    let (client, server) = fixture(
        OURS,
        json!([{"filename":"container.json","status":"modified"}]),
    )
    .await;
    let forge = Arc::new(FakeForge::default());
    let harness = ScriptedHarness::default();
    let providers = Providers::new()
        .provide(Arc::new(client))
        .provide::<dyn Forge>(forge.clone())
        .provide::<dyn Tracker>(Arc::new(FakeTracker::default()))
        .provide::<dyn Ages>(Arc::new(Aged))
        .provide(Arc::new(ScanTarget {
            owner: "owner".into(),
            author: "renovate[bot]".into(),
        }))
        .harness(harness.clone());
    let rt = Runtime::new(vec![Box::new(BuildFailures)], providers).in_mode(Mode::Live);
    let payload = suite_payload(
        &"owner/repo".parse().unwrap(),
        &"renovate/feature-4".parse().unwrap(),
        &H.parse().unwrap(),
        true,
        false,
    );
    assert_eq!(
        rt.ingest(Envelope {
            source: "github".into(),
            delivery_id: "integration-1".into(),
            kind: "github.check_suite.completed".into(),
            depth: 0,
            origin: Origin::Webhook,
            payload,
        })
        .await
        .unwrap(),
        Ingest::Queued
    );
    let outcomes = rt.drain().await.unwrap();
    assert!(matches!(outcomes.as_slice(), [Outcome::Ran { .. }]));
    rt.deliver().await.unwrap();
    assert_eq!(harness.calls(), 0);
    let pushes = forge.pushes.lock().unwrap();
    assert_eq!(pushes.len(), 1);
    let push = &pushes[0].1;
    assert_eq!(push.base.to_string(), H);
    assert_eq!(push.integration.as_ref().unwrap().base.to_string(), B);
    assert_eq!(push.hold.as_deref(), Some("almanac/trust"));
    assert!(push.patch.narrow(|patch| {
        match patch.changes.as_slice() {
            [
                Change::Write {
                    path,
                    content,
                    executable: false,
                },
            ] => {
                path == "container.json"
                    && STANDARD
                        .decode(content)
                        .is_ok_and(|bytes| bytes == EXPECTED.as_bytes())
            }
            _ => false,
        }
    }));
    assert_eq!(forge.applied.lock().unwrap()[0].1, AttestState::Pending);
    server.abort();
}

#[tokio::test]
async fn unsupported_file_shapes_and_update_scope_are_refused() {
    let one = json!([{"filename":"container.json","status":"modified"}]);
    assert!(
        prepared("extra\nfeature=4@selected\n", one.clone())
            .await
            .is_err()
    );
    assert!(
        prepared("image=also-changed\nfeature=4@selected\ngit=old\n", one)
            .await
            .is_err()
    );
    assert!(
        prepared(
            OURS,
            json!([{"filename":"container.json","status":"added"}])
        )
        .await
        .is_err()
    );
    assert!(
        prepared(
            OURS,
            json!([{"filename":"a","status":"modified"},{"filename":"b","status":"modified"}])
        )
        .await
        .is_err()
    );
    assert!(
        prepared(
            OURS,
            json!([{"filename":".github/workflows/ci.yml","status":"modified"}])
        )
        .await
        .is_err()
    );
}
