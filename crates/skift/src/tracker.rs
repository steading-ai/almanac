//! `File` and `Ask` as skift nodes. A finding is a task in the target's project. A question is the
//! same with `assignee_kind` USER, which makes it a gate that agents cannot claim.
use crate::client::Connect;
use almanac::prelude::*;
use serde_json::{Value, json};
use sha2::{Digest, Sha256};

const LABEL: &str = "almanac";
const SOURCE: &str = "almanac";
const KEY_ARTIFACT: &str = "almanac-key";
const PAGE: u32 = 100;
/// The longest slug skift accepts.
const LONGEST_SLUG: usize = 100;

/// Skift has no field for an external key yet, so each node carries its key in an artifact and a
/// retry looks for it first. Skift also dedupes on the request id, which covers an identical
/// retry. The key search is `already_filed`, the one place to change when skift grows a key.
pub struct SkiftTracker {
    client: Connect,
}

/// Where a target goes: the skift project, and the full name when it was dotted.
#[derive(Debug, PartialEq, Eq)]
struct Place {
    slug: String,
    area: Option<String>,
}

/// The first dotted segment is the project, lowercased and with `/` folded to `-` as skift
/// requires. The whole name is kept as the `area:` label.
fn place(target: &Slug) -> Result<Place, StepError> {
    let name = target.to_string();
    let first = name.split('.').next().unwrap_or_default();
    let slug = first.to_lowercase().replace('/', "-");
    if slug.is_empty() || slug.len() > LONGEST_SLUG {
        return Err(StepError(
            "the target does not start with a project name skift can use".into(),
        ));
    }
    let area = name.contains('.').then(|| format!("area:{name}"));
    Ok(Place { slug, area })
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

    /// Whether a node in `slug` already carries `key`. Skift's node listing leaves artifacts out,
    /// so each of almanac's nodes is read for them.
    async fn already_filed(&self, slug: &str, key: &str) -> Result<bool, StepError> {
        let mut token = String::new();
        loop {
            let list = json!({
                "filter": {"projects": [slug], "labels": [LABEL]},
                "pageSize": PAGE,
                "pageToken": token,
                "view": "VIEW_REFS",
            });
            let page = self.call("listing nodes", "ListNodes", list).await?;
            for node in page["nodes"].as_array().into_iter().flatten() {
                let reference = node["reference"].as_str().unwrap_or_default();
                let read = json!({"project": slug, "node": reference});
                let found = self.call("reading a node", "GetNode", read).await?;
                if carries(&found, key) {
                    return Ok(true);
                }
            }
            token = page["nextPageToken"]
                .as_str()
                .unwrap_or_default()
                .to_string();
            if token.is_empty() {
                return Ok(false);
            }
        }
    }

    async fn create(
        &self,
        key: &str,
        target: &Slug,
        title: &str,
        body: String,
        gate: bool,
    ) -> Result<(), StepError> {
        let Place { slug, area } = place(target)?;
        self.ensure_project(&slug).await?;
        if self.already_filed(&slug, key).await? {
            return Ok(());
        }
        let labels: Vec<String> = [LABEL.to_string()].into_iter().chain(area).collect();
        let mut node = json!({
            "alias": "filed",
            "kind": "task",
            "title": title,
            "body": body,
            "labels": labels,
        });
        if gate {
            node["assigneeKind"] = json!("ASSIGNEE_KIND_USER");
        }
        let artifact = json!({
            "name": KEY_ARTIFACT,
            "description": "The delivery key almanac filed this node under.",
            "parts": [{"text": {"text": key, "mediaType": "text/plain"}}],
            "metadata": {"source": SOURCE, "key": key},
        });
        let patch = json!({
            "requestId": request_id(key, title, &body),
            "project": slug,
            "ops": [
                {"createNode": node},
                {"attachArtifact": {"node": "filed", "artifact": artifact}},
            ],
        });
        self.call("filing the node", "ApplyPatch", patch)
            .await
            .map(drop)
    }
}

/// Whether a `GetNode` reply has an almanac artifact for `key`.
fn carries(node: &Value, key: &str) -> bool {
    let artifacts = node["artifacts"].as_array();
    artifacts.is_some_and(|all| {
        all.iter()
            .any(|a| a["metadata"]["source"] == SOURCE && a["metadata"]["key"] == key)
    })
}

impl Tracker for SkiftTracker {
    fn file<'a>(
        &'a self,
        key: &'a str,
        target: &'a Slug,
        title: &'a str,
        body: &'a Untrusted<String>,
    ) -> BoxFuture<'a, Result<(), StepError>> {
        Box::pin(async move { self.create(key, target, title, quoted(body)?, false).await })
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
            let text = match pull {
                Some(pull) => format!("About pull request #{pull}.\n\n{}", quoted(body)?),
                None => quoted(body)?,
            };
            self.create(key, target, question, text, true).await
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
    fn a_dotted_target_is_a_project_and_an_area() {
        let place = place(&slug("Brineworks.agent")).unwrap();
        assert_eq!(place.slug, "brineworks");
        assert_eq!(place.area.as_deref(), Some("area:Brineworks.agent"));
    }

    #[test]
    fn a_plain_target_has_no_area() {
        let place = place(&slug("owner/repo")).unwrap();
        assert_eq!(place.slug, "owner-repo");
        assert_eq!(place.area, None);
    }

    #[test]
    fn a_target_with_no_project_name_is_refused() {
        assert!(place(&slug(".agent")).is_err());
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
