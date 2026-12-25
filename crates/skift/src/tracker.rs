//! `File` and `Ask` as skift nodes. A finding is a task in the target's project. A question is the
//! same with `assignee_kind` USER, which makes it a gate that agents cannot claim. `Resolve`
//! completes the nodes, with the evidence as their result. A node whose body quotes `Untrusted`
//! text carries the label `untrusted-input`, so a worker can refuse it at claim time.
use crate::client::Connect;
use almanac::prelude::*;
use serde_json::{Value, json};
use sha2::{Digest, Sha256};

const LABEL: &str = "almanac";
/// How a request names the open status.
const OPEN: &str = "STATUS_OPEN";
/// How a reply names it: skift answers with the short lowercase enum name.
const OPEN_REPLY: &str = "open";
const KEY_LABEL: &str = "almanac-key";
/// Marks a node whose body quotes text an attacker could have written.
const UNTRUSTED_LABEL: &str = "untrusted-input";
/// The longest slug skift accepts.
const LONGEST_SLUG: usize = 100;

/// Skift has no field for an external key yet, so each node carries its key as the label
/// `almanac-key:<h>` and a retry looks for it first. Skift also dedupes on the request id, which
/// covers an identical retry. The label search is `already_filed`, the one place to change when
/// skift grows a key (steading-ai/skift#180).
pub struct SkiftTracker {
    client: Connect,
}

/// Skift's slug rule (`is_slug`): 1 to 100 characters, none of them `/`, `#` or whitespace.
fn is_slug(text: &str) -> bool {
    (1..=LONGEST_SLUG).contains(&text.len())
        && !text.contains(|c: char| c == '/' || c == '#' || c.is_whitespace())
}

/// The whole target, lowercased, is the skift project.
fn project(target: &Slug) -> Result<String, StepError> {
    let name = target.to_string().to_lowercase();
    if is_slug(&name) {
        Ok(name)
    } else {
        Err(StepError(format!(
            "the target `{name}` is not a skift project slug: 1 to {LONGEST_SLUG} characters, \
             none of `/`, `#` or whitespace"
        )))
    }
}

/// The label a node carries for its delivery key: the first 16 lowercase hex characters of the
/// SHA-256 of the key's UTF-8 bytes. An importer computes the same label.
fn key_label(key: &str) -> String {
    let digest = hex::encode(Sha256::digest(key.as_bytes()));
    format!("{KEY_LABEL}:{}", &digest[..16])
}

/// Shows tainted text as inert code, so nothing in it reads as an instruction to an agent that
/// claims the node. The fence outruns any backticks in the text.
fn quoted(body: &Untrusted<String>) -> Result<String, StepError> {
    let tagged = serde_json::to_value(body)?;
    let text = tagged["$untrusted"].as_str().unwrap_or_default();
    if text.is_empty() {
        return Ok(String::new());
    }
    let longest = text
        .split(|c| c != '`')
        .map(str::len)
        .max()
        .unwrap_or_default();
    let fence = "`".repeat(longest.max(2) + 1);
    Ok(format!("{fence}text\n{text}\n{fence}"))
}

/// Attributes the write to almanac, and makes an identical retry the same request.
fn request_id(key: &str, title: &str, body: &str) -> String {
    let mut hash = Sha256::new();
    for part in [key, title, body] {
        hash.update(part.len().to_be_bytes());
        hash.update(part);
    }
    format!("almanac-{}", hex::encode(hash.finalize()))
}

impl SkiftTracker {
    /// `address` is skift's unix socket path, or its `http://` or `https://` URL.
    pub fn new(address: &str) -> Result<Self, StepError> {
        Ok(Self {
            client: Connect::new(address)?,
        })
    }

    async fn call(&self, action: &str, method: &str, request: Value) -> Result<Value, StepError> {
        self.client
            .call(method, &request)
            .await
            .map_err(|failure| failure.during(action))
    }

    async fn ensure_project(&self, slug: &str) -> Result<(), StepError> {
        let asked = self
            .client
            .call("GetProject", &json!({"project": slug}))
            .await;
        match asked {
            Ok(_) => Ok(()),
            Err(failure) if failure.is_not_found() => {
                let create = json!({
                    "requestId": format!("almanac-project-{slug}"),
                    "title": slug,
                    "slug": slug,
                });
                self.call("creating the project", "CreateProject", create)
                    .await
                    .map(drop)
            }
            Err(failure) => Err(failure.during("looking up the project")),
        }
    }

    /// Whether a node in `slug` already carries the label for `key`, in any status. Skift's node
    /// listing leaves artifacts out, so the key travels as a label. This is the one function to
    /// swap when skift grows an external key.
    async fn already_filed(&self, slug: &str, key: &str) -> Result<bool, StepError> {
        let list = json!({
            "filter": {"projects": [slug], "labels": [LABEL, key_label(key)]},
            "pageSize": 1,
            "view": "VIEW_REFS",
        });
        let page = self.call("listing nodes", "ListNodes", list).await?;
        Ok(page["nodes"]
            .as_array()
            .is_some_and(|nodes| !nodes.is_empty()))
    }

    /// Files `untrusted` fenced under `preface`, and labels the node `untrusted-input` when the
    /// fence quotes anything.
    async fn create(
        &self,
        key: &str,
        target: &Slug,
        title: &str,
        preface: Option<String>,
        untrusted: &Untrusted<String>,
        gate: bool,
    ) -> Result<(), StepError> {
        let slug = project(target)?;
        self.ensure_project(&slug).await?;
        if self.already_filed(&slug, key).await? {
            return Ok(());
        }
        let shown = quoted(untrusted)?;
        let mut labels = vec![LABEL.to_string(), key_label(key)];
        if !shown.is_empty() {
            labels.push(UNTRUSTED_LABEL.to_string());
        }
        let body = match preface {
            Some(preface) if !shown.is_empty() => format!("{preface}\n\n{shown}"),
            Some(preface) => preface,
            None => shown,
        };
        let mut node = json!({
            "kind": "task",
            "title": title,
            "body": body,
            "labels": labels,
        });
        if gate {
            node["assigneeKind"] = json!("ASSIGNEE_KIND_USER");
        }
        let patch = json!({
            "requestId": request_id(key, title, &body),
            "project": slug,
            "ops": [{"createNode": node}],
        });
        self.call("filing the node", "ApplyPatch", patch)
            .await
            .map(drop)
    }

    /// The open nodes `item` names. A node almanac did not file is refused, not closed.
    async fn resolving(&self, slug: &str, item: &Resolving) -> Result<Vec<Value>, StepError> {
        match item {
            Resolving::Filed(keys) if keys.is_empty() => Ok(vec![]),
            Resolving::Filed(keys) => {
                let labels: Vec<String> = keys.iter().map(|k| key_label(k)).collect();
                let filter = json!({
                    "projects": [slug],
                    "labels": [LABEL],
                    "anyLabels": labels,
                    "status": OPEN,
                });
                let mut nodes = Vec::new();
                let mut token = String::new();
                loop {
                    let list = json!({"filter": filter, "pageToken": token, "view": "VIEW_REFS"});
                    let page = self.call("listing nodes", "ListNodes", list).await?;
                    nodes.extend(page["nodes"].as_array().cloned().unwrap_or_default());
                    // Skift's replies use the proto's own field names, not proto-JSON's camel case.
                    match page["next_page_token"].as_str() {
                        Some(next) if !next.is_empty() => token = next.to_string(),
                        _ => break,
                    }
                }
                Ok(nodes)
            }
            Resolving::Named(name) => {
                let name = name.to_string();
                let Ok(number) = name.trim_start_matches('#').parse::<u64>() else {
                    return Err(StepError(format!(
                        "`{name}` is not a node number, so there is no node in {slug} to close; \
                         name a skift node by its number"
                    )));
                };
                let get =
                    json!({"project": slug, "node": format!("#{number}"), "view": "VIEW_SUMMARY"});
                let found = self.call("reading the node", "GetNode", get).await?;
                let node = found["node"].clone();
                let filed = node["labels"]
                    .as_array()
                    .is_some_and(|labels| labels.iter().any(|l| l.as_str() == Some(LABEL)));
                if !filed {
                    return Err(StepError(format!(
                        "{slug}#{number} has no `{LABEL}` label, so almanac did not file it and \
                         will not close it; close it by hand if it is done"
                    )));
                }
                Ok(vec![node])
            }
        }
    }

    /// Completes `node` with `evidence` as its result. A node already done or dropped is left
    /// alone, and an identical retry is the same request.
    async fn close(
        &self,
        key: &str,
        slug: &str,
        node: &Value,
        evidence: &str,
    ) -> Result<(), StepError> {
        if node["status"].as_str() != Some(OPEN_REPLY) {
            return Ok(());
        }
        // Proto JSON writes an int64 as a string.
        let number = &node["number"];
        let Some(number) = number
            .as_str()
            .and_then(|n| n.parse::<u64>().ok())
            .or(number.as_u64())
        else {
            return Err(StepError(format!(
                "a node in {slug} came back with no number, so it cannot be closed; this is a \
                 bug in almanac or a change in skift's API"
            )));
        };
        let reference = format!("#{number}");
        let shown = quoted(&Untrusted::new(evidence.to_string()))?;
        let body = format!("Closing on this evidence:\n\n{shown}");
        let patch = json!({
            "requestId": request_id(key, &reference, &body),
            "project": slug,
            "ops": [{"completeNode": {"node": reference, "result": {"body": body}}}],
        });
        self.call("closing the node", "ApplyPatch", patch)
            .await
            .map(drop)
    }
}

impl Tracker for SkiftTracker {
    fn file<'a>(
        &'a self,
        key: &'a str,
        target: &'a Slug,
        title: &'a str,
        body: &'a Untrusted<String>,
    ) -> BoxFuture<'a, Result<(), StepError>> {
        Box::pin(async move { self.create(key, target, title, None, body, false).await })
    }

    fn ask<'a>(
        &'a self,
        key: &'a str,
        target: &'a Slug,
        pull: Option<u64>,
        question: &'a str,
        body: &'a Untrusted<String>,
    ) -> BoxFuture<'a, Result<(), StepError>> {
        Box::pin(async move {
            let preface = pull.map(|pull| format!("About pull request #{pull}."));
            self.create(key, target, question, preface, body, true)
                .await
        })
    }

    fn resolve<'a>(
        &'a self,
        key: &'a str,
        target: &'a Slug,
        item: &'a Resolving,
        evidence: &'a str,
    ) -> BoxFuture<'a, Result<(), StepError>> {
        Box::pin(async move {
            let slug = project(target)?;
            for node in self.resolving(&slug, item).await? {
                self.close(key, &slug, &node, evidence).await?;
            }
            Ok(())
        })
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn slug(text: &str) -> Slug {
        text.parse().unwrap()
    }

    #[test]
    fn a_dotted_target_is_its_own_lowercased_project() {
        assert_eq!(
            project(&slug("Brineworks.agent")).unwrap(),
            "brineworks.agent"
        );
    }

    #[test]
    fn a_target_that_cannot_be_a_slug_is_refused() {
        let error = project(&slug("owner/repo")).unwrap_err();
        assert!(
            error.0.contains("owner/repo") && error.0.contains("`/`"),
            "{}",
            error.0
        );
        assert!(project(&slug(&"a".repeat(101))).is_err());
    }

    #[test]
    fn a_key_label_is_16_hex_of_the_sha256() {
        // sha256("abc") = ba7816bf8f01cfea414140de5dae2223...
        assert_eq!(key_label("abc"), "almanac-key:ba7816bf8f01cfea");
    }

    #[test]
    fn a_request_id_follows_the_content() {
        let same = request_id("k", "t", "b");
        assert_eq!(same, request_id("k", "t", "b"));
        assert!(same.starts_with("almanac-"));
        assert_ne!(same, request_id("k", "t", "c"));
        assert_ne!(request_id("ab", "c", "d"), request_id("a", "bc", "d"));
    }
}
