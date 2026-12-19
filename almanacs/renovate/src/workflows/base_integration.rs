//! Bounded integration of a one-line update with a newer target branch.
use almanac::prelude::*;
use base64::{Engine, engine::general_purpose::STANDARD};
use github::client::GithubClient;
use serde_json::Value;

observed! {
    pub struct Preparation {
        pub head: Sha,
        pub base: Sha,
        pub target_ref: Slug,
        pub tree: Sha,
        pub path: Slug,
        pub expected: Untrusted<String>,
    }
}

impl Preparation {
    pub fn integration(&self) -> Integration {
        Integration {
            head: self.head.clone(),
            base: self.base.clone(),
            target_ref: self.target_ref.clone(),
            tree: self.tree.clone(),
            conflict_paths: vec![self.path.to_string()],
        }
    }
}

fn unsupported(reason: &str) -> StepError {
    StepError(format!(
        "base integration unsupported: {reason}; leave this PR for Renovate or a person"
    ))
}

/// All reads are recorded by the caller's observation. No preparation is accepted from an agent.
pub async fn prepare(
    client: &GithubClient,
    repo: &Slug,
    number: u64,
    head: &Sha,
) -> Result<Preparation, StepError> {
    let repo = repo.to_string();
    let pull = client.pull(&repo, number).await?;
    if pull["head"]["sha"] != head.to_string() || pull["mergeable"] != false {
        return Err(unsupported("the head or conflict state changed"));
    }
    let target: Slug = pull["base"]["ref"]
        .as_str()
        .ok_or_else(|| unsupported("missing target branch"))?
        .parse()?;
    let current = client
        .get(&format!("/repos/{repo}/git/ref/heads/{target}"))
        .await?;
    let base: Sha = current["object"]["sha"]
        .as_str()
        .ok_or_else(|| unsupported("missing target tip"))?
        .parse()?;
    let comparison = client
        .get(&format!("/repos/{repo}/compare/{base}...{head}"))
        .await?;
    let files = comparison["files"]
        .as_array()
        .ok_or_else(|| unsupported("missing update comparison"))?;
    if files.len() != 1
        || files[0]["status"] != "modified"
        || files[0].get("previous_filename").is_some()
    {
        return Err(unsupported(
            "the update must modify exactly one existing file",
        ));
    }
    let path = files[0]["filename"]
        .as_str()
        .ok_or_else(|| unsupported("missing update path"))?;
    let ancestor: Sha = comparison["merge_base_commit"]["sha"]
        .as_str()
        .ok_or_else(|| unsupported("missing merge base"))?
        .parse()?;
    let old = github::integration::source_text(client, &repo, &ancestor, path).await?;
    let ours = github::integration::source_text(client, &repo, head, path).await?;
    let theirs = github::integration::source_text(client, &repo, &base, path).await?;
    let expected = github::integration::expected_resolution(&old, &ours, &theirs)?;
    // Refuse unsupported paths before returning a resolution for policy to check.
    let probe = Untrusted::new(Patch {
        changes: vec![Change::Write {
            path: path.into(),
            content: STANDARD.encode(expected.as_bytes()),
            executable: false,
        }],
        diff: String::new(),
        answer: Value::Null,
        usage: Value::Null,
    });
    DEFAULT_POLICY
        .check(&probe, head)
        .map_err(|_| unsupported("the conflict path is denied by patch policy"))?;
    let commit = client
        .get(&format!("/repos/{repo}/git/commits/{base}"))
        .await?;
    Ok(Preparation {
        head: head.clone(),
        base,
        target_ref: target,
        tree: commit["tree"]["sha"].as_str().unwrap_or_default().parse()?,
        path: path.parse()?,
        expected: Untrusted::new(expected),
    })
}
