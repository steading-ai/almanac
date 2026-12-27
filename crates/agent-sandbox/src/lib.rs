//! Shared sandbox lifecycle and tools for agent conversations.
use almanac::agent::Grant;
use almanac::cx::StepError;
use base64::Engine;
use futures::future::BoxFuture;
use sandbox::{Sandbox, SandboxId, SandboxSpec, WORKDIR};
use serde_json::{Value, json};
use std::sync::Arc;
use std::time::Duration;

/// The input field holding a base64 tar of the checkout. The harness takes it out, so it never
/// reaches the model.
pub const WORKSPACE_FIELD: &str = "$workspace";
/// The input field naming a commit to check out, as `{"repo": ..., "sha": ...}`. Like the
/// workspace, it is taken out before the model sees the input.
pub const CHECKOUT_FIELD: &str = "$checkout";
const PATCH_TIMEOUT: Duration = Duration::from_secs(60);
const FETCH_TIMEOUT: Duration = Duration::from_secs(900);
const TAIL_LINES: usize = 60;
const SOURCE_PATH: &str = ".almanac/source.tar.gz";
const DEPENDENCIES_PATH: &str = ".dependencies.tar";
/// Runs no package code: each of these only downloads what a lockfile names. See ADR 1.
const FETCH_SCRIPT: &str = "set -e; \
    if [ -f Cargo.lock ]; then cargo fetch --locked; fi; \
    find . -name go.sum -not -path './node_modules/*' -not -path './.cache/*' | while read -r sum; do \
      (cd \"$(dirname \"$sum\")\" && GOWORK=off go mod download); done; \
    if [ -f pnpm-lock.yaml ]; then pnpm fetch --ignore-scripts --store-dir /work/.cache/pnpm; fi; \
    if [ -f package-lock.json ]; then \
      npm install --ignore-scripts --no-audit --no-fund --cache /work/.cache/npm || \
      echo 'npm install failed: the cache holds what it reached' >&2; fi; \
    mkdir -p .cargo .cache; \
    tar -cf .dependencies.tar .cargo .cache";
const LINK_MODE: &str = "120000";
const EXECUTABLE_MODE: &str = "100755";

/// Where a commit's source comes from.
pub trait Checkouts: Send + Sync {
    /// A gzipped tar with one top directory.
    fn tarball<'a>(
        &'a self,
        repo: &'a str,
        sha: &'a str,
    ) -> BoxFuture<'a, Result<Vec<u8>, StepError>>;
}

/// An agent adapter. Tools, when present, operate only inside the sandbox.
pub trait Conversation: Send + Sync {
    fn converse<'a>(
        &'a self,
        prompt: &'a str,
        input: Value,
        tools: Option<SandboxTools>,
    ) -> BoxFuture<'a, Result<(String, Value), StepError>>;
}

pub struct Session {
    timeout: Duration,
    verify: Option<String>,
    sandbox: Option<(Arc<dyn Sandbox>, SandboxSpec)>,
    checkouts: Option<Arc<dyn Checkouts>>,
    fetching: Option<SandboxSpec>,
}

fn step(reason: impl std::fmt::Display) -> StepError {
    StepError(reason.to_string())
}

/// A sandbox this harness made. One dropped before `destroy` finishes, as when a cancelled run's
/// future is dropped, is abandoned rather than left running.
struct Made<'a> {
    sandbox: &'a dyn Sandbox,
    id: SandboxId,
    ended: bool,
}

impl<'a> Made<'a> {
    async fn create(sandbox: &'a dyn Sandbox, spec: &SandboxSpec) -> Result<Self, StepError> {
        let id = sandbox.create(spec).await.map_err(step)?;
        Ok(Self {
            sandbox,
            id,
            ended: false,
        })
    }

    async fn destroy(mut self) -> Result<(), StepError> {
        let destroyed = self.sandbox.destroy(&self.id).await;
        self.ended = destroyed.is_ok();
        destroyed.map_err(step)
    }
}

impl Drop for Made<'_> {
    fn drop(&mut self) {
        if !self.ended {
            self.sandbox.abandon(&self.id);
        }
    }
}

impl Session {
    pub fn new(timeout: Duration, verify: Option<String>) -> Self {
        Self {
            timeout,
            verify,
            sandbox: None,
            checkouts: None,
            fetching: None,
        }
    }

    pub fn with_checkouts(mut self, checkouts: Arc<dyn Checkouts>) -> Self {
        self.checkouts = Some(checkouts);
        self
    }

    /// Fetches a checkout's dependencies first, in a separate sandbox with no agent in it, because
    /// the agent's sandbox has no network.
    pub fn with_fetching(mut self, spec: SandboxSpec) -> Self {
        self.fetching = Some(spec);
        self
    }

    /// Unpacks in the sandbox, so a hostile archive is never read on the host.
    async fn unpack_source(
        &self,
        sandbox: &dyn Sandbox,
        id: &SandboxId,
        wrapped: Vec<u8>,
    ) -> Result<(), StepError> {
        sandbox.upload(id, wrapped).await.map_err(step)?;
        let unpack = format!("tar -xzf {SOURCE_PATH} --strip-components=1 && rm -rf .almanac");
        captured(sandbox, id, &unpack).await.map(|_| ())
    }

    async fn fetch_dependencies(
        &self,
        sandbox: &dyn Sandbox,
        spec: &SandboxSpec,
        wrapped: Vec<u8>,
    ) -> Result<Vec<u8>, StepError> {
        let made = Made::create(sandbox, spec).await?;
        let id = made.id.clone();
        let fetched = async {
            self.unpack_source(sandbox, &id, wrapped).await?;
            let out = sandbox
                .exec(&id, FETCH_SCRIPT, FETCH_TIMEOUT)
                .await
                .map_err(step)?;
            if out.exit_code != 0 {
                return Err(step(format!(
                    "fetching dependencies failed: {}",
                    out.stderr
                )));
            }
            sandbox.download(&id, DEPENDENCIES_PATH).await.map_err(step)
        };
        let result = fetched.await;
        let destroyed = made.destroy().await;
        let archive = result?;
        destroyed?;
        Ok(archive)
    }

    async fn check_out(
        &self,
        sandbox: &dyn Sandbox,
        id: &SandboxId,
        wanted: Value,
    ) -> Result<(), StepError> {
        let source = self
            .checkouts
            .as_ref()
            .ok_or_else(|| step("a checkout was asked for and none is configured"))?;
        let repo = wanted["repo"].as_str().unwrap_or_default();
        let sha = wanted["sha"].as_str().unwrap_or_default();
        let wrapped = wrapped_source(source.tarball(repo, sha).await?)?;
        if let Some(spec) = &self.fetching {
            let dependencies = self
                .fetch_dependencies(sandbox, spec, wrapped.clone())
                .await?;
            sandbox.upload(id, dependencies).await.map_err(step)?;
            let unpack = format!("tar -xf {DEPENDENCIES_PATH} && rm {DEPENDENCIES_PATH}");
            captured(sandbox, id, &unpack).await?;
        }
        self.unpack_source(sandbox, id, wrapped).await
    }

    /// Where sessions that may write do their work. Without this they are refused.
    pub fn with_sandbox(mut self, sandbox: Arc<dyn Sandbox>, spec: SandboxSpec) -> Self {
        self.sandbox = Some((sandbox, spec));
        self
    }

    /// One session. Workflows reach this through `Cx`, which records it.
    pub async fn run(
        &self,
        prompt: &str,
        grant: Grant,
        input: Value,
        conversation: &dyn Conversation,
    ) -> Result<Value, StepError> {
        if grant.egress || grant.secrets {
            return Err(step(
                "this harness runs only sessions with no egress and no secrets",
            ));
        }
        if !grant.write {
            let (text, _) = conversation.converse(prompt, input, None).await?;
            return parse_answer(&text);
        }
        let (sandbox, spec) = self
            .sandbox
            .as_ref()
            .ok_or_else(|| step("a session that may write needs a sandbox"))?;
        let made = Made::create(sandbox.as_ref(), spec).await?;
        let outcome = self
            .sandboxed(sandbox.clone(), &made.id, prompt, input, conversation)
            .await;
        let destroyed = made.destroy().await;
        let value = outcome?;
        destroyed?;
        Ok(value)
    }

    async fn sandboxed(
        &self,
        sandbox: Arc<dyn Sandbox>,
        id: &SandboxId,
        prompt: &str,
        mut input: Value,
        conversation: &dyn Conversation,
    ) -> Result<Value, StepError> {
        if let Some(encoded) = input
            .as_object_mut()
            .and_then(|o| o.remove(WORKSPACE_FIELD))
        {
            let text = encoded.as_str().unwrap_or_default();
            let archive = base64::engine::general_purpose::STANDARD
                .decode(text)
                .map_err(step)?;
            sandbox.upload(id, archive).await.map_err(step)?;
        }
        if let Some(wanted) = input.as_object_mut().and_then(|o| o.remove(CHECKOUT_FIELD)) {
            self.check_out(sandbox.as_ref(), id, wanted).await?;
        }
        baseline(sandbox.as_ref(), id).await?;
        let tools = SandboxTools {
            sandbox: sandbox.clone(),
            id: id.clone(),
            timeout: self.timeout,
        };
        let (text, usage) = conversation.converse(prompt, input, Some(tools)).await?;
        // The patch is the result here, and the closing message only describes it, so prose
        // costs nothing but the structure.
        let answer = parse_answer(&text).unwrap_or(Value::String(text));
        // Read first: checks can leave files behind, and those are not the agent's change.
        let changes = changes(sandbox.as_ref(), id).await?;
        let diff = captured(sandbox.as_ref(), id, "git diff --cached --binary").await?;
        let verified = match &self.verify {
            Some(command) => {
                let out = sandbox
                    .exec(id, command, self.timeout)
                    .await
                    .map_err(step)?;
                json!({"exit_code": out.exit_code, "tail": tail(&out.stdout, &out.stderr)})
            }
            None => Value::Null,
        };
        Ok(json!({
            "answer": answer, "changes": changes, "diff": diff, "usage": usage, "verified": verified,
        }))
    }
}

/// A commit to diff against, so the patch holds only what the agent changed. Scratch space, the
/// dependency cache, and build output are excluded, because a repository may not ignore them.
async fn baseline(sandbox: &dyn Sandbox, id: &SandboxId) -> Result<(), StepError> {
    let command = "git init -q . && mkdir -p .git/info && \
                   printf '.tmp/\\n.cargo/\\n.cache/\\ntarget/\\nnode_modules/\\n__pycache__/\\n' >> .git/info/exclude && git add -A && \
                   git -c user.name=almanac -c user.email=almanac@localhost \
                   commit -q --allow-empty -m baseline";
    let out = sandbox
        .exec(id, command, PATCH_TIMEOUT)
        .await
        .map_err(step)?;
    if out.exit_code != 0 {
        return Err(step(format!(
            "could not set up the checkout: {}",
            out.stderr
        )));
    }
    Ok(())
}

/// A plain tar holding the gzipped source as one file, so `Sandbox::upload` can place it without
/// the host reading what is inside.
fn wrapped_source(tarball: Vec<u8>) -> Result<Vec<u8>, StepError> {
    let mut builder = tar::Builder::new(vec![]);
    let mut header = tar::Header::new_gnu();
    header.set_size(tarball.len() as u64);
    header.set_mode(0o644);
    header.set_cksum();
    builder
        .append_data(&mut header, SOURCE_PATH, tarball.as_slice())
        .map_err(step)?;
    builder.into_inner().map_err(step)
}

async fn captured(
    sandbox: &dyn Sandbox,
    id: &SandboxId,
    command: &str,
) -> Result<String, StepError> {
    let out = sandbox
        .exec(id, command, PATCH_TIMEOUT)
        .await
        .map_err(step)?;
    if out.exit_code != 0 {
        return Err(step(format!("`{command}` failed: {}", out.stderr)));
    }
    Ok(out.stdout)
}

/// What the agent changed, as file changes. Everything read here is the agent's to shape, and
/// a false report only changes what the patch policy sees and what gets pushed.
async fn changes(sandbox: &dyn Sandbox, id: &SandboxId) -> Result<Vec<Value>, StepError> {
    let raw = "git add -A && git diff --cached --raw --no-renames --abbrev=40 -z";
    let listing = captured(sandbox, id, raw).await?;
    let mut fields = listing.split('\0');
    let mut changes = vec![];
    while let (Some(meta), Some(path)) = (fields.next(), fields.next()) {
        let columns: Vec<&str> = meta.trim_start_matches(':').split(' ').collect();
        let [_, mode, _, blob, status] = columns[..] else {
            return Err(step("unreadable change list"));
        };
        changes.push(if status == "D" {
            json!({"Delete": {"path": path}})
        } else if mode == LINK_MODE {
            json!({"Link": {"path": path}})
        } else if blob.len() == 40 && blob.chars().all(|c| c.is_ascii_hexdigit()) {
            let read = format!("git cat-file blob {blob} | base64 | tr -d '\\n'");
            let content = captured(sandbox, id, &read).await?;
            let executable = mode == EXECUTABLE_MODE;
            json!({"Write": {"path": path, "content": content, "executable": executable}})
        } else {
            return Err(step("unreadable change list"));
        });
    }
    Ok(changes)
}

/// The end of a command's output, where a failure usually shows.
fn tail(stdout: &str, stderr: &str) -> String {
    let all = format!("{stdout}{stderr}");
    let lines: Vec<&str> = all.lines().collect();
    lines[lines.len().saturating_sub(TAIL_LINES)..].join("\n")
}

/// Accepts JSON alone or inside a code fence. Anything else is a failure, not a guess.
fn parse_answer(text: &str) -> Result<Value, StepError> {
    let trimmed = text.trim();
    let inner = trimmed
        .strip_prefix("```json")
        .or_else(|| trimmed.strip_prefix("```"))
        .and_then(|t| t.strip_suffix("```"))
        .unwrap_or(trimmed);
    serde_json::from_str(inner.trim()).map_err(|e| step(format!("output is not JSON: {e}")))
}

/// The agent's only tools. All effects happen in the sandbox.
#[derive(Clone)]
pub struct SandboxTools {
    pub sandbox: Arc<dyn Sandbox>,
    pub id: SandboxId,
    pub timeout: Duration,
}

impl SandboxTools {
    pub fn definitions(&self) -> Vec<Value> {
        definitions()
    }

    pub async fn call(&self, name: &str, arguments: &Value) -> Result<String, String> {
        let text = |key: &str| arguments[key].as_str().unwrap_or_default();
        let command = match name {
            "exec" => text("command").to_string(),
            "read_file" => format!("cat -- {}", quoted(&inside(text("path")))),
            "write_file" => {
                let path = quoted(&inside(text("path")));
                let content = quoted(text("content"));
                format!("mkdir -p \"$(dirname -- {path})\" && printf %s {content} > {path}")
            }
            other => return Err(format!("unknown tool `{other}`")),
        };
        let out = self
            .sandbox
            .exec(&self.id, &command, self.timeout)
            .await
            .map_err(|e| e.to_string())?;
        let shown = format!("exit {}\n{}{}", out.exit_code, out.stdout, out.stderr);
        match out.exit_code {
            0 => Ok(shown),
            _ => Err(shown),
        }
    }
}

fn tool(name: &str, description: &str, properties: Value, required: &[&str]) -> Value {
    json!({
        "name": name,
        "description": description,
        "inputSchema": {"type": "object", "properties": properties, "required": required},
    })
}

fn definitions() -> Vec<Value> {
    let text = json!({"type": "string"});
    vec![
        tool(
            "exec",
            "Run a shell command in the checkout. There is no network.",
            json!({"command": text}),
            &["command"],
        ),
        tool(
            "read_file",
            "Read a file in the checkout.",
            json!({"path": text}),
            &["path"],
        ),
        tool(
            "write_file",
            "Replace a file in the checkout.",
            json!({"path": text, "content": text}),
            &["path", "content"],
        ),
    ]
}

/// Quotes a value for the sandbox's shell. The value came from the model.
fn quoted(text: &str) -> String {
    format!("'{}'", text.replace('\'', r"'\''"))
}

fn inside(path: &str) -> String {
    match path.strip_prefix('/') {
        Some(_) => path.to_string(),
        None => format!("{WORKDIR}/{path}"),
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use futures::executor::block_on;
    use sandbox::FakeSandbox;

    struct Answer;

    impl Conversation for Answer {
        fn converse<'a>(
            &'a self,
            prompt: &'a str,
            input: Value,
            tools: Option<SandboxTools>,
        ) -> BoxFuture<'a, Result<(String, Value), StepError>> {
            Box::pin(async move {
                assert_eq!(prompt, "Fix.");
                assert_eq!(input, json!({"observed": {"$untrusted": "text"}}));
                let tools = tools.expect("write session has sandbox tools");
                tools
                    .call("write_file", &json!({"path": "answer", "content": "done"}))
                    .await
                    .map_err(step)?;
                Ok(("{}".into(), json!({"tokens": 7})))
            })
        }
    }

    #[test]
    fn shared_session_keeps_workspace_out_of_conversation_and_records_usage() {
        block_on(async {
            let sandbox = Arc::new(FakeSandbox::default());
            let session = Session::new(Duration::from_secs(1), None)
                .with_sandbox(sandbox.clone(), SandboxSpec::agent("test"));
            let result = session
                .run(
                    "Fix.",
                    Grant {
                        write: true,
                        egress: false,
                        secrets: false,
                    },
                    json!({"observed": {"$untrusted": "text"}, "$workspace": ""}),
                    &Answer,
                )
                .await
                .unwrap();
            assert_eq!(result["answer"], json!({}));
            assert_eq!(result["usage"], json!({"tokens": 7}));
            assert_eq!(sandbox.alive(), 0);
        });
    }
}
