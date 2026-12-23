//! Skift's Connect protocol, as JSON over unary POSTs. Skift serves it on a unix socket and on
//! HTTP, and the one address string says which. See `proto/skift/v1/service.proto` in
//! <https://github.com/steading-ai/skift> for the messages, which travel as proto-JSON.
use almanac::prelude::StepError;
use reqwest::header::CONTENT_TYPE;
use serde_json::Value;
use std::time::Duration;

const SERVICE: &str = "skift.v1.GraphService";
const TIMEOUT: Duration = Duration::from_secs(30);
/// Over a unix socket the host is a placeholder: the socket is the destination.
const SOCKET_HOST: &str = "http://skift";

/// Why a call failed. Neither form carries anything the server or the transport said in free
/// text, since that can echo the request, and the request holds tainted text.
#[derive(Debug)]
pub enum Failure {
    /// Skift answered with a Connect error. `code` is Connect's own, such as `not_found`.
    Refused { status: u16, code: String },
    /// No usable answer: the connection failed, timed out, or the reply was not Connect JSON.
    Unreachable(&'static str),
}

impl Failure {
    pub fn is_not_found(&self) -> bool {
        matches!(self, Failure::Refused { code, .. } if code == "not_found")
    }

    pub fn during(self, action: &str) -> StepError {
        StepError(match self {
            Failure::Refused { status, code } => {
                format!("skift refused {action}: HTTP {status}, code `{code}`")
            }
            Failure::Unreachable(why) => format!("skift could not be reached for {action}: {why}"),
        })
    }
}

pub struct Connect {
    http: reqwest::Client,
    base: String,
}

impl Connect {
    /// `address` is an `http://` or `https://` URL, or else the path of a unix socket.
    pub fn new(address: &str) -> Result<Self, StepError> {
        let builder = reqwest::Client::builder().timeout(TIMEOUT);
        let web = address.starts_with("http://") || address.starts_with("https://");
        let (builder, base) = if web {
            (builder, address.trim_end_matches('/').to_string())
        } else {
            (builder.unix_socket(address), SOCKET_HOST.to_string())
        };
        let http = builder
            .build()
            .map_err(|_| StepError("the skift client could not be built".into()))?;
        Ok(Self { http, base })
    }

    pub async fn call(&self, method: &str, request: &Value) -> Result<Value, Failure> {
        let response = self
            .http
            .post(format!("{}/{SERVICE}/{method}", self.base))
            .header(CONTENT_TYPE, "application/json")
            .header("Connect-Protocol-Version", "1")
            .json(request)
            .send()
            .await
            .map_err(|e| {
                Failure::Unreachable(if e.is_timeout() {
                    "timed out"
                } else if e.is_connect() {
                    "connection failed"
                } else {
                    "request failed"
                })
            })?;
        let status = response.status();
        let body: Value = response
            .json()
            .await
            .map_err(|_| Failure::Unreachable("the reply was not JSON"))?;
        if status.is_success() {
            return Ok(body);
        }
        let code = body["code"].as_str().filter(|c| is_code(c));
        Err(Failure::Refused {
            status: status.as_u16(),
            code: code.unwrap_or("unknown").to_string(),
        })
    }
}

/// Connect codes are short snake_case words. Anything else is not one, so it is not repeated.
fn is_code(code: &str) -> bool {
    code.len() <= 32 && code.chars().all(|c| c.is_ascii_lowercase() || c == '_')
}
