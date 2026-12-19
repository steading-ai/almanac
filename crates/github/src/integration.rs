//! A bounded resolution preserves every base line except the one Renovate changed.
use crate::client::GithubClient;
use almanac::prelude::{DEFAULT_POLICY, Sha, StepError};
use base64::{Engine, engine::general_purpose::STANDARD};

fn unsupported(reason: &str) -> StepError {
    StepError(format!(
        "base integration unsupported: {reason}; leave this PR for Renovate or a person"
    ))
}

/// Read only a bounded, regular non-executable UTF-8 blob at a pinned commit.
pub async fn source_text(
    client: &GithubClient,
    repo: &str,
    commit: &Sha,
    path: &str,
) -> Result<String, StepError> {
    let commit = client
        .get(&format!("/repos/{repo}/git/commits/{commit}"))
        .await?;
    let tree: Sha = commit["tree"]["sha"]
        .as_str()
        .ok_or_else(|| unsupported("integration commit has no tree"))?
        .parse()
        .map_err(|_| unsupported("integration tree is invalid"))?;
    let tree = client
        .get(&format!("/repos/{repo}/git/trees/{tree}?recursive=1"))
        .await?;
    if tree["truncated"] == true {
        return Err(unsupported("integration tree listing is truncated"));
    }
    let entry = tree["tree"]
        .as_array()
        .and_then(|entries| entries.iter().find(|entry| entry["path"] == path))
        .ok_or_else(|| unsupported("integration file is missing"))?;
    if entry["mode"] != "100644" || entry["type"] != "blob" {
        return Err(unsupported(
            "integration file is not regular non-executable text",
        ));
    }
    let blob: Sha = entry["sha"]
        .as_str()
        .ok_or_else(|| unsupported("integration file has no blob"))?
        .parse()
        .map_err(|_| unsupported("integration blob is invalid"))?;
    let blob = client
        .get(&format!("/repos/{repo}/git/blobs/{blob}"))
        .await?;
    if blob["encoding"] != "base64" {
        return Err(unsupported("integration blob encoding is unsupported"));
    }
    let content = blob["content"]
        .as_str()
        .ok_or_else(|| unsupported("integration blob has no content"))?;
    let compact: String = content
        .chars()
        .filter(|c| !c.is_ascii_whitespace())
        .collect();
    let bytes = STANDARD
        .decode(compact)
        .map_err(|_| unsupported("integration blob encoding is invalid"))?;
    if bytes.contains(&0) || bytes.len() > DEFAULT_POLICY.max_bytes {
        return Err(unsupported("integration blob is binary or oversized"));
    }
    String::from_utf8(bytes).map_err(|_| unsupported("integration blob is not UTF-8"))
}

/// Accept exactly one changed line between O and H, conflicting with the same line in B.
/// Preserve the original line endings and every other byte of B.
pub fn expected_resolution(old: &str, ours: &str, theirs: &str) -> Result<String, StepError> {
    let old: Vec<_> = old.split_inclusive('\n').collect();
    let ours: Vec<_> = ours.split_inclusive('\n').collect();
    let mut theirs: Vec<_> = theirs.split_inclusive('\n').collect();
    let reject = || unsupported("integration requires exactly one conflicting changed line");
    if old.len() != ours.len() || old.len() != theirs.len() {
        return Err(reject());
    }
    let changed: Vec<_> = old
        .iter()
        .zip(&ours)
        .enumerate()
        .filter_map(|(i, (a, b))| (a != b).then_some(i))
        .collect();
    if changed.len() != 1 {
        return Err(reject());
    }
    let i = changed[0];
    if theirs[i] == old[i] || theirs[i] == ours[i] {
        return Err(reject());
    }
    // A stable non-whitespace prefix ties this line to the same declaration. The
    // common suffix, when present, also has to survive on the base side.
    let old_line = old[i].trim_end_matches(['\r', '\n']);
    let ours_line = ours[i].trim_end_matches(['\r', '\n']);
    let theirs_line = theirs[i].trim_end_matches(['\r', '\n']);
    let prefix: String = old_line
        .chars()
        .zip(ours_line.chars())
        .take_while(|(a, b)| a == b)
        .map(|(a, _)| a)
        .collect();
    let suffix: String = old_line
        .chars()
        .rev()
        .zip(ours_line.chars().rev())
        .take_while(|(a, b)| a == b)
        .map(|(a, _)| a)
        .collect::<String>()
        .chars()
        .rev()
        .collect();
    if prefix.trim().is_empty()
        || !theirs_line.starts_with(&prefix)
        || !theirs_line.ends_with(&suffix)
    {
        return Err(reject());
    }
    theirs[i] = ours[i];
    Ok(theirs.concat())
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn preserves_unrelated_base_changes_and_line_endings() {
        assert_eq!(
            expected_resolution("a\npin=old\nz", "a\npin=new\nz", "B\npin=conflict\nZ").unwrap(),
            "B\npin=new\nZ"
        );
        assert_eq!(
            expected_resolution("pin=old\r\n", "pin=new\r\n", "pin=conflict\r\n").unwrap(),
            "pin=new\r\n"
        );
    }
    #[test]
    fn refuses_insertions_multiple_changes_and_nonconflicts() {
        for (o, h, b) in [
            ("a\nb", "c\nd", "e\nf"),
            ("a", "a\nb", "c"),
            ("a", "a", "b"),
            ("a", "b", "a"),
            ("a", "b", "b"),
            (
                "before\npin=1\nafter",
                "before\npin=2\nafter",
                "pin=3\nunrelated\nafter",
            ),
        ] {
            assert!(expected_resolution(o, h, b).is_err());
        }
    }
}
