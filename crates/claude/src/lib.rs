//! A `Harness` on the Claude Code CLI, built as `docs/adrs/0001-agent-sandbox.md` decides: the
//! agent loop runs here with no tools of its own, and its only tools are sandbox calls.
mod mcp;
pub mod stub;

use almanac::agent::{Grant, Harness, Pass};
use almanac::cx::StepError;
use futures::future::BoxFuture;
use sandbox::{Sandbox, SandboxSpec};
use serde_json::{Value, json};
use std::process::Stdio;
use std::sync::Arc;
use std::time::Duration;
use tokio::io::{AsyncBufReadExt, AsyncWriteExt, BufReader};
use tokio::process::{Child, Command};

pub use agent_sandbox::{CHECKOUT_FIELD, Checkouts, WORKSPACE_FIELD};
use agent_sandbox::{Conversation, SandboxTools, Session};

#[derive(Clone)]
pub struct ClaudeConfig {
    pub binary: String,
    pub api_key: String,
    /// A `claude setup-token`, used in place of `api_key`.
    pub oauth_token: Option<String>,
    /// Overrides the API endpoint. Tests point this at a stub.
    pub base_url: Option<String>,
    pub model: Option<String>,
    /// Tokens a session may use before it is killed, cached ones included, because a long
    /// session's context is nearly all cache reads.
    pub token_budget: u64,
    pub timeout: Duration,
    pub max_turns: u32,
    /// Stops a session at this spend, if the CLI reports one.
    pub max_budget_usd: Option<f64>,
    /// Run after the agent finishes and before the patch is read, to record whether the
    /// repository's own checks pass.
    pub verify: Option<String>,
    /// Uses the CLI's own login from this home, for local evaluation with no API key.
    pub home: Option<String>,
    /// Replaces `--bare`, which refuses an OAuth token. See the ADR.
    pub isolation_flags: Vec<String>,
}

/// What stands in for `--bare`, with [`UNBARE_ENV`].
const UNBARE_FLAGS: [&str; 2] = ["--setting-sources=", "--disable-slash-commands"];
const UNBARE_ENV: [(&str, &str); 3] = [
    ("ENABLE_TOOL_SEARCH", "false"),
    ("CLAUDE_CODE_DISABLE_AUTO_MEMORY", "1"),
    ("CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "1"),
];

impl ClaudeConfig {
    pub fn new(api_key: impl Into<String>) -> Self {
        Self {
            binary: "claude".to_string(),
            api_key: api_key.into(),
            oauth_token: None,
            base_url: None,
            model: None,
            token_budget: 2_000_000,
            timeout: Duration::from_secs(1800),
            max_turns: 60,
            max_budget_usd: None,
            verify: None,
            home: None,
            isolation_flags: vec!["--bare".to_string()],
        }
    }

    /// Authenticates with a `claude setup-token` rather than an API key.
    pub fn oauth(token: impl Into<String>) -> Self {
        Self {
            oauth_token: Some(token.into()),
            isolation_flags: UNBARE_FLAGS.map(str::to_string).to_vec(),
            ..Self::new("")
        }
    }
}

pub struct ClaudeHarness {
    config: ClaudeConfig,
    session: Session,
}

fn step(reason: impl std::fmt::Display) -> StepError {
    StepError(reason.to_string())
}

impl ClaudeHarness {
    pub fn new(config: ClaudeConfig) -> Self {
        let session = Session::new(config.timeout, config.verify.clone());
        Self { config, session }
    }

    pub fn with_checkouts(mut self, checkouts: Arc<dyn Checkouts>) -> Self {
        self.session = self.session.with_checkouts(checkouts);
        self
    }

    pub fn with_fetching(mut self, spec: SandboxSpec) -> Self {
        self.session = self.session.with_fetching(spec);
        self
    }

    pub fn with_sandbox(mut self, sandbox: Arc<dyn Sandbox>, spec: SandboxSpec) -> Self {
        self.session = self.session.with_sandbox(sandbox, spec);
        self
    }

    pub async fn session(
        &self,
        prompt: &str,
        grant: Grant,
        input: Value,
    ) -> Result<Value, StepError> {
        self.session.run(prompt, grant, input, self).await
    }

    fn command(&self, prompt: &str, home: &str, tools: Option<&mcp::Tools>) -> Command {
        let c = &self.config;
        let mut command = Command::new(&c.binary);
        command
            .args(["-p", "--tools", "", "--strict-mcp-config"])
            .args(&c.isolation_flags)
            .args(["--no-session-persistence", "--verbose"])
            .args(["--output-format", "stream-json"])
            .args(["--max-turns", &c.max_turns.to_string()])
            .args(["--system-prompt", prompt]);
        if let Some(model) = &c.model {
            command.args(["--model", model]);
        }
        if let Some(tools) = tools {
            command
                .args(["--mcp-config", &tools.config])
                .arg("--allowedTools")
                .args(mcp::allowed());
        }
        command
            .env_clear()
            .env("PATH", std::env::var("PATH").unwrap_or_default())
            .env("HOME", c.home.as_deref().unwrap_or(home))
            .current_dir(home)
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .stderr(Stdio::null())
            .kill_on_drop(true);
        if !c.api_key.is_empty() {
            command.env("ANTHROPIC_API_KEY", &c.api_key);
        }
        if let Some(token) = &c.oauth_token {
            command
                .env("CLAUDE_CODE_OAUTH_TOKEN", token)
                .envs(UNBARE_ENV);
        }
        if let Some(budget) = c.max_budget_usd {
            command.args(["--max-budget-usd", &budget.to_string()]);
        }
        if let Some(url) = &c.base_url {
            command.env("ANTHROPIC_BASE_URL", url);
        }
        command
    }

    async fn conversation(
        &self,
        prompt: &str,
        input: Value,
        tools: Option<&mcp::Tools>,
    ) -> Result<(String, Value), StepError> {
        let home = tempfile::tempdir().map_err(step)?;
        let home_path = home.path().to_string_lossy().into_owned();
        let mut child = self
            .command(prompt, &home_path, tools)
            .spawn()
            .map_err(|e| step(format!("cannot run {}: {e}", self.config.binary)))?;
        let mut stdin = child.stdin.take().expect("stdin was piped");
        stdin
            .write_all(input.to_string().as_bytes())
            .await
            .map_err(step)?;
        drop(stdin);
        let reading = read_result(&mut child, self.config.token_budget);
        let result = tokio::time::timeout(self.config.timeout, reading).await;
        let _ = child.kill().await;
        match result {
            Err(_) => Err(step(format!(
                "session killed: over its {}s time limit",
                self.config.timeout.as_secs()
            ))),
            Ok(finished) => finished,
        }
    }
}

fn tokens(usage: &Value) -> u64 {
    [
        "input_tokens",
        "output_tokens",
        "cache_creation_input_tokens",
        "cache_read_input_tokens",
    ]
    .iter()
    .filter_map(|k| usage[k].as_u64())
    .sum()
}

async fn read_result(child: &mut Child, budget: u64) -> Result<(String, Value), StepError> {
    let stdout = child.stdout.take().expect("stdout was piped");
    let mut lines = BufReader::new(stdout).lines();
    let mut used = 0;
    let mut counted = None;
    while let Some(line) = lines.next_line().await.map_err(step)? {
        let Ok(event) = serde_json::from_str::<Value>(&line) else {
            continue;
        };
        match event["type"].as_str() {
            Some("assistant") => {
                // A message arrives as one event per content block, each repeating its usage.
                let id = event["message"]["id"].as_str().map(str::to_string);
                if id.is_none() || id != counted {
                    used += tokens(&event["message"]["usage"]);
                }
                counted = id;
                if used > budget {
                    return Err(step(format!(
                        "session killed: used {used} tokens of a {budget} budget"
                    )));
                }
            }
            Some("result") => {
                if event["is_error"].as_bool().unwrap_or(false) {
                    let reason = event["subtype"].as_str().unwrap_or("unknown");
                    let cost = &event["total_cost_usd"];
                    return Err(step(format!(
                        "session failed: {reason}, costing {cost} USD"
                    )));
                }
                let usage = json!({
                    "tokens": used,
                    "cost_usd": event["total_cost_usd"],
                    "turns": event["num_turns"],
                });
                let text = event["result"].as_str().unwrap_or_default().to_string();
                return Ok((text, usage));
            }
            _ => {}
        }
    }
    Err(step("session ended without a result"))
}

impl Conversation for ClaudeHarness {
    fn converse<'a>(
        &'a self,
        prompt: &'a str,
        input: Value,
        tools: Option<SandboxTools>,
    ) -> BoxFuture<'a, Result<(String, Value), StepError>> {
        Box::pin(async move {
            let tools = match tools {
                Some(tools) => Some(mcp::serve(tools).await?),
                None => None,
            };
            self.conversation(prompt, input, tools.as_ref()).await
        })
    }
}

impl Harness for ClaudeHarness {
    fn run<'a>(
        &'a self,
        _: &'a Pass,
        prompt: &'a str,
        grant: Grant,
        input: Value,
    ) -> BoxFuture<'a, Result<Value, StepError>> {
        Box::pin(self.session(prompt, grant, input))
    }
}
