//! What a `Fixer` hands back, and the deterministic check that decides whether it may be pushed.
//! A patch is a list of file changes, not diff text, so nothing parses hostile diff syntax, and a
//! rename is a delete and a write, so both of its paths are checked.
use crate::taint::{Sha, Slug, Untrusted};
use base64::{Engine, engine::general_purpose::STANDARD};
use serde::{Deserialize, Serialize};

/// A file's new state. Paths and content are hostile.
#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
pub enum Change {
    Write {
        path: String,
        /// Base64, because a patch can change binary files.
        content: String,
        executable: bool,
    },
    Delete {
        path: String,
    },
    /// A symbolic link. Always rejected: a link can point a later write somewhere else.
    Link {
        path: String,
    },
}

impl Change {
    fn path(&self) -> &str {
        match self {
            Self::Write { path, .. } | Self::Delete { path } | Self::Link { path } => path,
        }
    }
}

#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
pub struct Patch {
    pub changes: Vec<Change>,
    /// The same changes as a diff, for people to read. Never applied.
    pub diff: String,
    /// What the agent said it did, for people to read. An agent that changed nothing says why
    /// here.
    #[serde(default)]
    pub answer: serde_json::Value,
    /// What the session used, kept in the run log so its cost can be read later.
    #[serde(default)]
    pub usage: serde_json::Value,
}

crate::clean! {
    /// Why a patch was refused. It names a reason and not a path, because paths are hostile.
    pub enum Rejection { Empty, UnsafePath, Denied, Link, Binary, TooManyFiles, TooLarge, IntegrationHead, OutsideConflict, ConflictMarkers }
}

/// Which paths a patch may not touch. Matching ignores case.
#[derive(Clone, Copy, Debug)]
pub struct PatchPolicy {
    /// Refused at any depth, as a directory or a file.
    pub denied_names: &'static [&'static str],
    /// Refused at the repository root only.
    pub denied_at_root: &'static [&'static str],
    pub max_files: usize,
    pub max_bytes: usize,
}

/// A pushed patch runs in CI, which may hold secrets, so everything that configures CI, the
/// toolchain, or Renovate is out of reach unless a workflow declares otherwise.
pub const DEFAULT_POLICY: PatchPolicy = PatchPolicy {
    denied_names: &[
        ".git",
        ".github",
        ".gitlab-ci.yml",
        ".circleci",
        ".buildkite",
        ".husky",
        ".envrc",
        ".gitmodules",
        ".gitattributes",
    ],
    denied_at_root: &[
        "renovate.json",
        "renovate.json5",
        ".renovaterc",
        ".renovaterc.json",
        ".renovaterc.json5",
        "mise.toml",
        ".mise.toml",
        "mise.local.toml",
        ".tool-versions",
    ],
    max_files: 50,
    max_bytes: 1024 * 1024,
};

/// Pinned, deterministic integration prepared by the repository provider, never by a model.
/// `tree` preserves clean base changes; the patch may only resolve `conflict_paths`.
#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
pub struct Integration {
    pub head: Sha,
    pub base: Sha,
    pub target_ref: Slug,
    pub tree: Sha,
    pub conflict_paths: Vec<String>,
}

/// A policy-accepted patch for a known head. Cannot be deserialized, so model-written data
/// cannot pose as checked. Only the policy constructs this value.
#[derive(Clone, Debug)]
pub struct Checked {
    patch: Patch,
    base: Sha,
    integration: Option<Box<Integration>>,
}

impl Checked {
    pub fn patch(&self) -> &Patch {
        &self.patch
    }

    pub fn base(&self) -> &Sha {
        &self.base
    }

    pub fn integration(&self) -> Option<&Integration> {
        self.integration.as_deref()
    }
}

/// A path's components, or `None` if it cannot be trusted to mean what it appears to mean.
fn components(path: &str) -> Option<Vec<String>> {
    let forbidden = |c: char| c.is_control() || c == '\\' || c == ':';
    if path.is_empty() || path.starts_with('/') || path.chars().any(forbidden) {
        return None;
    }
    let parts: Vec<&str> = path.split('/').collect();
    let unsafe_part = |p: &&str| {
        // Some filesystems drop trailing dots and spaces, so `.github.` could mean `.github`.
        p.is_empty() || p.ends_with('.') || p.ends_with(' ')
    };
    if parts.iter().any(unsafe_part) {
        return None;
    }
    Some(parts.iter().map(|p| p.to_lowercase()).collect())
}

/// A line as a comparison sees it. Indentation and a trailing comma move with the lines around it.
fn bare_line(line: &str) -> &str {
    line.trim().trim_end_matches(',')
}

impl Patch {
    /// Whether `line` is still in `path` after this patch. A path it leaves alone keeps its lines.
    pub fn keeps(&self, path: &str, line: &str) -> bool {
        self.changes
            .iter()
            .filter(|change| change.path() == path)
            .all(|change| match change {
                Change::Write { content, .. } => STANDARD.decode(content).is_ok_and(|bytes| {
                    let text = String::from_utf8_lossy(&bytes);
                    text.lines().any(|kept| bare_line(kept) == bare_line(line))
                }),
                _ => false,
            })
    }
}

/// A pushed patch runs in CI, and nobody can review bytes. Git's own test: a NUL means binary.
fn is_binary(content: &str) -> bool {
    STANDARD
        .decode(content)
        .is_ok_and(|bytes| bytes.contains(&0))
}

impl PatchPolicy {
    fn allows(&self, parts: &[String]) -> bool {
        let named = |p: &String| self.denied_names.iter().any(|d| d.eq_ignore_ascii_case(p));
        let at_root = |p: &String| {
            self.denied_at_root
                .iter()
                .any(|d| d.eq_ignore_ascii_case(p))
        };
        !parts.iter().any(named) && !parts.first().is_some_and(at_root)
    }

    fn review(&self, patch: &Patch) -> Result<(), Rejection> {
        if patch.changes.is_empty() {
            return Err(Rejection::Empty);
        }
        if patch.changes.len() > self.max_files {
            return Err(Rejection::TooManyFiles);
        }
        let mut bytes = 0;
        for change in &patch.changes {
            let parts = components(change.path()).ok_or(Rejection::UnsafePath)?;
            if !self.allows(&parts) {
                return Err(Rejection::Denied);
            }
            match change {
                Change::Link { .. } => return Err(Rejection::Link),
                Change::Write { content, .. } => {
                    if is_binary(content) {
                        return Err(Rejection::Binary);
                    }
                    bytes += content.len();
                }
                Change::Delete { .. } => {}
            }
        }
        if bytes > self.max_bytes {
            return Err(Rejection::TooLarge);
        }
        Ok(())
    }

    /// The only way to a `Checked`. A forge later refuses it unless `base` is still the branch's
    /// head, which is how a patch is known to apply cleanly.
    pub fn check(&self, patch: &Untrusted<Patch>, base: &Sha) -> Result<Checked, Rejection> {
        let inner = patch.inner();
        self.review(inner)?;
        Ok(Checked {
            patch: inner.clone(),
            base: base.clone(),
            integration: None,
        })
    }

    /// Accept only a resolution delta over a provider-prepared, pinned integration tree.
    pub fn check_integration(
        &self,
        patch: &Untrusted<Patch>,
        head: &Sha,
        integration: &Integration,
    ) -> Result<Checked, Rejection> {
        if &integration.head != head {
            return Err(Rejection::IntegrationHead);
        }
        let mut checked = self.check(patch, head)?;
        if integration.conflict_paths.len() != 1 || checked.patch.changes.len() != 1 {
            return Err(Rejection::OutsideConflict);
        }
        for change in &checked.patch.changes {
            if !matches!(change, Change::Write { .. }) {
                return Err(Rejection::OutsideConflict);
            }
            if !integration
                .conflict_paths
                .iter()
                .any(|path| path == change.path())
            {
                return Err(Rejection::OutsideConflict);
            }
            if let Change::Write { content, .. } = change {
                let bytes = STANDARD.decode(content).map_err(|_| Rejection::Binary)?;
                if String::from_utf8_lossy(&bytes).lines().any(|line| {
                    ["<<<<<<<", "|||||||", "=======", ">>>>>>>"]
                        .iter()
                        .any(|marker| line.trim_start().starts_with(marker))
                }) {
                    return Err(Rejection::ConflictMarkers);
                }
            }
        }
        checked.integration = Some(Box::new(integration.clone()));
        Ok(checked)
    }
}
