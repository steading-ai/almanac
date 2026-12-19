//! Persisted task handoffs over Skift's existing Connect API. The host validates the readback
//! before starting an agent; the agent never receives this client or the ticket.
use crate::client::Connect;
use almanac::prelude::{BoxFuture, StepError, Untrusted};
use almanac::tasks::{TaskRequest, TaskTicket, TaskTickets};
use serde::{Deserialize, Serialize, de::DeserializeOwned};
use serde_json::{Value, json};
use sha2::{Digest, Sha256};
use std::collections::HashMap;

/// Stores an agent's exact prompt and input before the agent starts.
pub struct SkiftTickets {
    client: Connect,
    namespace: String,
}

fn error(message: &str) -> StepError {
    StepError(format!(
        "ALM-TASK-SKIFT: Skift ticket handoff {message}; no agent was started; \
         check Skift access and retry the run"
    ))
}

fn digest(parts: &[&str]) -> String {
    let mut hash = Sha256::new();
    for part in parts {
        hash.update((part.len() as u64).to_be_bytes());
        hash.update(part.as_bytes());
    }
    hex::encode(hash.finalize())
}

#[derive(Serialize, Deserialize)]
struct Content {
    prompt: String,
    input: Value,
}

impl SkiftTickets {
    /// `address` is Skift's absolute unix socket path or HTTP service origin. Keep it and its
    /// transport access in the assignor, not in an agent sandbox.
    pub fn new(address: &str, namespace: &str) -> Result<Self, StepError> {
        if address.is_empty() || namespace.is_empty() {
            return Err(error(
                "requires an address and a nonempty application namespace",
            ));
        }
        if !address.contains("://") && !std::path::Path::new(address).is_absolute() {
            return Err(error("requires an absolute unix socket path"));
        }
        if address.contains("://") {
            let url =
                reqwest::Url::parse(address).map_err(|_| error("has an invalid service origin"))?;
            if !matches!(url.scheme(), "http" | "https")
                || url.host_str().is_none()
                || !url.username().is_empty()
                || url.password().is_some()
                || url.query().is_some()
                || url.fragment().is_some()
                || url.path() != "/"
            {
                return Err(error(
                    "requires an HTTP service origin without embedded credentials",
                ));
            }
        }
        Ok(Self {
            client: Connect::new(address).map_err(|_| error("could not configure its client"))?,
            namespace: namespace.into(),
        })
    }

    async fn call<T: DeserializeOwned>(&self, method: &str, body: Value) -> Result<T, StepError> {
        let response = self
            .client
            .call(method, &body)
            .await
            .map_err(|failure| error(&failure.during(method).0))?;
        serde_json::from_value(response).map_err(|_| error("returned an invalid response"))
    }

    /// Each workflow gets one project per application namespace.
    async fn project(&self, workflow: &str) -> Result<String, StepError> {
        #[derive(Deserialize)]
        struct Project {
            id: String,
        }
        #[derive(Deserialize)]
        struct Created {
            project: Project,
        }
        let id = digest(&[&self.namespace, workflow]);
        let created: Created = self
            .call(
                "CreateProject",
                json!({
                    "requestId": format!("almanac:project:{id}"),
                    "title": format!("{}: {workflow}", self.namespace),
                    "slug": format!("almanac-{}", &id[..24]),
                }),
            )
            .await?;
        if created.project.id.is_empty() {
            return Err(error("returned a project without an id"));
        }
        Ok(created.project.id)
    }

    async fn handoff(&self, request: &TaskRequest) -> Result<Untrusted<TaskTicket>, StepError> {
        let project = self.project(&request.workflow).await?;
        let content = Content {
            prompt: request.prompt.clone(),
            input: request.input.clone(),
        };
        let body =
            serde_json::to_string(&content).map_err(|_| error("could not encode the task"))?;
        #[derive(Deserialize)]
        struct Patched {
            aliases: HashMap<String, String>,
        }
        let patched: Patched = self
            .call(
                "ApplyPatch",
                json!({
                    "requestId": format!("almanac:task:{}", digest(&[&self.namespace, &request.idempotency_key])),
                    "project": project,
                    "ops": [{"createNode": {
                        "alias": "ticket",
                        "kind": "task",
                        "title": format!("{} / {} / {}", request.agent, request.run_id, request.occurrence),
                        "body": body,
                        "labels": ["untrusted-input"],
                    }}],
                    "view": "VIEW_FULL",
                }),
            )
            .await?;
        let reference = patched
            .aliases
            .get("ticket")
            .filter(|reference| !reference.is_empty())
            .ok_or_else(|| error("returned no ticket reference"))?;
        #[derive(Deserialize)]
        struct Node {
            id: String,
            body: String,
        }
        #[derive(Deserialize)]
        struct Read {
            node: Node,
        }
        let read: Read = self
            .call(
                "GetNode",
                json!({"project": project, "node": reference, "view": "VIEW_FULL"}),
            )
            .await?;
        let stored: Content = serde_json::from_str(&read.node.body)
            .map_err(|_| error("returned a ticket with invalid content"))?;
        if read.node.id.is_empty()
            || stored.prompt != request.prompt
            || stored.input != request.input
        {
            return Err(error("returned changed ticket content or no ticket id"));
        }
        Ok(Untrusted::new(TaskTicket {
            id: read.node.id,
            prompt: stored.prompt,
            input: stored.input,
        }))
    }
}

impl TaskTickets for SkiftTickets {
    fn create<'a>(
        &'a self,
        request: &'a TaskRequest,
    ) -> BoxFuture<'a, Result<Untrusted<TaskTicket>, StepError>> {
        Box::pin(self.handoff(request))
    }
}
