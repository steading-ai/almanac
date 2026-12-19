//! Bounded integrations use only local HTTP fakes.
use almanac::prelude::*;
use github::client::{Auth, GithubClient};
use github::forge::{CommitAuthor, GithubForge};
use serde_json::{Value, json};
use wiremock::{
    Mock, MockServer, ResponseTemplate,
    matchers::{method, path},
};

fn sha(c: &str) -> String {
    c.repeat(40)
}
fn push() -> Push {
    let h = sha("a");
    Push {
        repo: "owner/repo".parse().unwrap(),
        pull: 1,
        branch: "renovate/x".parse().unwrap(),
        message: "resolve conflict".into(),
        hold: Some("almanac/trust".into()),
        base: h.parse().unwrap(),
        integration: Some(Box::new(Integration {
            head: h.parse().unwrap(),
            base: sha("b").parse().unwrap(),
            target_ref: "main".parse().unwrap(),
            tree: sha("c").parse().unwrap(),
            conflict_paths: vec!["package.json".into()],
        })),
        patch: Untrusted::new(Patch {
            changes: vec![Change::Write {
                path: "package.json".into(),
                content: "cGluPW5ldw==".into(),
                executable: false,
            }],
            diff: String::new(),
            answer: Value::Null,
            usage: Value::Null,
        }),
    }
}
async fn get(server: &MockServer, endpoint: &str, body: Value) {
    Mock::given(method("GET"))
        .and(path(endpoint))
        .respond_with(ResponseTemplate::new(200).set_body_json(body))
        .mount(server)
        .await;
}
async fn fixture(target: &str, files: Value, tree: &str) -> (MockServer, GithubForge) {
    let server = MockServer::start().await;
    get(&server, "/repos/owner/repo/pulls/1", json!({
        "state":"open", "head":{"ref":"renovate/x","sha":sha("a"),"repo":{"full_name":"owner/repo"}},
        "base":{"ref":"main","sha":sha("0")}
    })).await;
    get(
        &server,
        "/repos/owner/repo/git/ref/heads/main",
        json!({"object":{"sha":target}}),
    )
    .await;
    get(
        &server,
        &format!("/repos/owner/repo/compare/{}...{}", sha("b"), sha("a")),
        json!({"files":files,"merge_base_commit":{"sha":sha("0")}}),
    )
    .await;
    get(
        &server,
        &format!("/repos/owner/repo/git/commits/{}", sha("b")),
        json!({"tree":{"sha":tree}}),
    )
    .await;
    for (commit, tree_id, blob_id, content) in [
        (sha("0"), sha("1"), sha("2"), "cGluPW9sZA=="),
        (sha("a"), sha("3"), sha("4"), "cGluPW5ldw=="),
        (sha("b"), tree.to_string(), sha("5"), "cGluPWJhc2U="),
    ] {
        if commit != sha("b") {
            get(
                &server,
                &format!("/repos/owner/repo/git/commits/{commit}"),
                json!({"tree":{"sha":tree_id}}),
            )
            .await;
        }
        get(
            &server,
            &format!("/repos/owner/repo/git/trees/{tree_id}"),
            json!({"truncated":false,"tree":[{
                "path":"package.json","mode":"100644","type":"blob","sha":blob_id
            }]}),
        )
        .await;
        get(
            &server,
            &format!("/repos/owner/repo/git/blobs/{blob_id}"),
            json!({"encoding":"base64","content":content}),
        )
        .await;
    }
    for endpoint in ["git/blobs", "git/trees", "git/commits"] {
        Mock::given(method("POST"))
            .and(path(format!("/repos/owner/repo/{endpoint}")))
            .respond_with(ResponseTemplate::new(201).set_body_json(json!({"sha":sha("d")})))
            .mount(&server)
            .await;
    }
    Mock::given(method("POST"))
        .and(path(format!("/repos/owner/repo/statuses/{}", sha("d"))))
        .respond_with(ResponseTemplate::new(201).set_body_json(json!({})))
        .mount(&server)
        .await;
    Mock::given(method("PATCH"))
        .and(path("/repos/owner/repo/git/refs/heads/renovate/x"))
        .respond_with(ResponseTemplate::new(200).set_body_json(json!({})))
        .mount(&server)
        .await;
    let client = GithubClient::new(server.uri(), Auth::Token("local".into()));
    (server, GithubForge::new(client, CommitAuthor::default()))
}
fn files() -> Value {
    json!([{"filename":"package.json", "status":"modified"}])
}

#[tokio::test]
async fn integration_preserves_the_base_tree_and_commits_with_both_parents() {
    let (server, forge) = fixture(&sha("b"), files(), &sha("c")).await;
    forge.push("key", &push()).await.unwrap();
    let requests = server.received_requests().await.unwrap();
    let writes: Vec<_> = requests.iter().filter(|r| r.method != "GET").collect();
    let tree: Value = serde_json::from_slice(&writes[1].body).unwrap();
    assert_eq!(tree["base_tree"], sha("c"));
    assert_eq!(tree["tree"][0]["path"], "package.json");
    let commit: Value = serde_json::from_slice(&writes[2].body).unwrap();
    assert_eq!(commit["parents"], json!([sha("a"), sha("b")]));
    assert!(writes[3].url.path().contains("statuses"));
    assert!(writes[4].url.path().contains("refs/heads"));
    let update: Value = serde_json::from_slice(&writes[4].body).unwrap();
    assert_eq!(update["force"], false);
    // PR.base.sha is deliberately stale; the actual target ref is authoritative.
    assert_eq!(
        requests
            .iter()
            .filter(|r| r.url.path().ends_with("git/ref/heads/main"))
            .count(),
        2
    );
}

#[tokio::test]
async fn changed_target_or_forged_preparation_is_refused_before_any_write() {
    for (target, files, tree) in [
        (sha("e"), files(), sha("c")),
        (
            sha("b"),
            json!([{"filename":"package.json","status":"modified"},{"filename":"other","status":"modified"}]),
            sha("c"),
        ),
        (sha("b"), files(), sha("e")),
        (
            sha("b"),
            json!([{"filename":"package.json","status":"renamed"}]),
            sha("c"),
        ),
    ] {
        let (server, forge) = fixture(&target, files, &tree).await;
        assert!(forge.push("key", &push()).await.is_err());
        assert!(
            server
                .received_requests()
                .await
                .unwrap()
                .iter()
                .all(|r| r.method == "GET")
        );
    }
}

#[tokio::test]
async fn a_resolution_cannot_change_other_base_bytes_or_executable_mode() {
    for (content, executable) in [("b3RoZXI=", false), ("cGluPW5ldw==", true)] {
        let (server, forge) = fixture(&sha("b"), files(), &sha("c")).await;
        let mut push = push();
        push.patch = Untrusted::new(Patch {
            changes: vec![Change::Write {
                path: "package.json".into(),
                content: content.into(),
                executable,
            }],
            diff: String::new(),
            answer: Value::Null,
            usage: Value::Null,
        });
        assert!(forge.push("key", &push).await.is_err());
        assert!(
            server
                .received_requests()
                .await
                .unwrap()
                .iter()
                .all(|r| r.method == "GET")
        );
    }
}

#[tokio::test]
async fn either_tip_moving_during_object_creation_prevents_ref_update() {
    use std::sync::{
        Arc,
        atomic::{AtomicUsize, Ordering},
    };
    for base_moves in [false, true] {
        let (server, forge) = fixture(&sha("b"), files(), &sha("c")).await;
        let calls = Arc::new(AtomicUsize::new(0));
        let endpoint = if base_moves {
            "/repos/owner/repo/git/ref/heads/main"
        } else {
            "/repos/owner/repo/pulls/1"
        };
        Mock::given(method("GET")).and(path(endpoint))
            .respond_with(move |_: &wiremock::Request| {
                let moved = calls.fetch_add(1, Ordering::SeqCst) > 0;
                let body = if base_moves {
                    json!({"object":{"sha": if moved {sha("e")} else {sha("b")}}})
                } else {
                    json!({"state":"open","head":{"ref":"renovate/x","sha":if moved {sha("e")} else {sha("a")},"repo":{"full_name":"owner/repo"}},"base":{"ref":"main"}})
                };
                ResponseTemplate::new(200).set_body_json(body)
            }).with_priority(1).mount(&server).await;
        assert!(forge.push("key", &push()).await.is_err());
        let requests = server.received_requests().await.unwrap();
        assert!(requests.iter().any(|r| r.method == "POST"));
        assert!(requests.iter().all(|r| r.method != "PATCH"));
    }
}

#[tokio::test]
async fn an_already_published_integration_is_not_repeated_after_the_target_moves() {
    let (server, forge) = fixture(&sha("e"), files(), &sha("c")).await;
    Mock::given(method("GET"))
        .and(path("/repos/owner/repo/pulls/1"))
        .respond_with(ResponseTemplate::new(200).set_body_json(json!({
            "state":"open", "head":{"ref":"renovate/x","sha":sha("d"),"repo":{"full_name":"owner/repo"}},
            "base":{"ref":"main"}
        })))
        .with_priority(1)
        .mount(&server)
        .await;
    get(
        &server,
        &format!("/repos/owner/repo/git/commits/{}", sha("d")),
        json!({
            "message":"resolve conflict\n\nAlmanac-Key: key"
        }),
    )
    .await;
    forge.push("key", &push()).await.unwrap();
    assert!(
        server
            .received_requests()
            .await
            .unwrap()
            .iter()
            .all(|r| r.method == "GET")
    );
}
