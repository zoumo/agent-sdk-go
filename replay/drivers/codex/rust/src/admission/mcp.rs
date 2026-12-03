use std::fs::{self, File};
use std::io::{BufRead, BufReader};
use std::path::PathBuf;
use std::time::Duration;

use anyhow::{Context, Result, bail, ensure};
use codex_app_server_protocol::{McpToolCallStatus, ThreadItem, ThreadItemPayload};
use serde_json::{Value, json};
use sha2::{Digest, Sha256};
use tokio::process::{Child, Command};
use tokio::time::{sleep, timeout};

use crate::{Plan, Runtime, reap, record_receipt};

const SERVER: &str = "admission_fixture";
const TOOL: &str = "replay_token";
const TOKEN_PREFIX: &str = "REPLAY_MCP_";
pub(super) const CONFIG_KEY: &str = "mcp_servers.admission_fixture";
const SCRIPT: &str = include_str!("mcp_fixture.py");

pub(super) struct Fixture {
    pub(super) config: Value,
    token: Option<String>,
    calls: Option<PathBuf>,
    server: Option<Child>,
}

impl Fixture {
    pub(super) async fn prepare(runtime: &Runtime, plan: &Plan) -> Result<Option<Self>> {
        let transport = match plan.case_id.as_str() {
            "SDK-CASE-046" => "stdio",
            "SDK-CASE-047" => "http",
            _ => return Ok(None),
        };
        let parameters = &plan.scenario["parameters"];
        ensure!(
            parameters["mcpTransport"] == transport && parameters["mcpTool"] == TOOL,
            "MCP fixture does not match case transport and tool"
        );
        if runtime.replay {
            let config = recorded_config(runtime)?;
            if transport == "stdio" {
                let args = config["args"]
                    .as_array()
                    .context("missing recorded stdio arguments")?;
                ensure!(
                    config["command"] == "python3"
                        && args.len() == 6
                        && args[0] == "-u"
                        && args[1] == "-c"
                        && args[3] == "stdio"
                        && args[4].as_str().is_some_and(valid_token)
                        && config.get("url").is_none(),
                    "wrong recorded stdio MCP fixture"
                );
                return Ok(Some(Self {
                    token: args[4].as_str().map(str::to_owned),
                    config,
                    calls: None,
                    server: None,
                }));
            }
            ensure!(
                config.get("command").is_none() && config["url"].as_str().is_some_and(loopback_mcp),
                "wrong recorded HTTP MCP fixture"
            );
            return Ok(Some(Self {
                config,
                token: None,
                calls: None,
                server: None,
            }));
        }

        let token = format!(
            "{TOKEN_PREFIX}{:x}",
            Sha256::digest(runtime.root.as_os_str().as_encoded_bytes())
        );
        let calls = runtime.tmp.join("codex-mcp-calls");
        ensure!(
            !calls.try_exists()?,
            "unexpected pre-existing MCP call receipt"
        );
        if transport == "stdio" {
            return Ok(Some(Self {
                config: json!({"command": "python3", "args": ["-u", "-c", SCRIPT, "stdio", token, calls]}),
                token: Some(token),
                calls: Some(calls),
                server: None,
            }));
        }
        let address = runtime.tmp.join("codex-mcp-listener");
        ensure!(
            !address.try_exists()?,
            "unexpected pre-existing MCP listener receipt"
        );
        let mut server = Command::new("python3")
            .args(["-u", "-c", SCRIPT, "http", &token])
            .arg(&calls)
            .arg(&address)
            .kill_on_drop(true)
            .spawn()
            .context("start loopback MCP fixture")?;
        let ready = timeout(Duration::from_secs(5), async {
            loop {
                match fs::read_to_string(&address) {
                    Ok(url) if loopback_mcp(&url) => return Ok(url),
                    Ok(_) => bail!("fixture returned an invalid loopback URL"),
                    Err(error) if error.kind() == std::io::ErrorKind::NotFound => (),
                    Err(error) => return Err(error.into()),
                }
                ensure!(
                    server.try_wait()?.is_none(),
                    "MCP fixture exited before listening"
                );
                sleep(Duration::from_millis(10)).await;
            }
        })
        .await;
        let url = match ready {
            Ok(Ok(url)) => url,
            failed => {
                let _ = server.kill().await;
                failed.context("waiting for MCP fixture")??
            }
        };
        Ok(Some(Self {
            config: json!({"url": url}),
            token: Some(token),
            calls: Some(calls),
            server: Some(server),
        }))
    }

    pub(super) async fn stop(&mut self) -> Result<()> {
        if let Some(mut server) = self.server.take() {
            ensure!(server.try_wait()?.is_none(), "MCP server exited early");
            server.start_kill()?;
            reap(&mut server).await?;
        }
        Ok(())
    }

    pub(super) fn verify_call(&self) -> Result<()> {
        if let Some(calls) = &self.calls {
            let receipt = fs::read_to_string(calls).context("read actual MCP service calls")?;
            ensure!(
                receipt.lines().eq(self.token.iter().map(String::as_str)),
                "MCP fixture must receive exactly one call"
            );
        }
        Ok(())
    }
}

fn recorded_config(runtime: &Runtime) -> Result<Value> {
    let raw = File::open(runtime.raw.join("raw.jsonl"))?;
    for line in BufReader::new(raw).lines() {
        let frame: Value = serde_json::from_str(&line?)?;
        if frame["direction"] == "c2s" && frame["wire"]["method"] == "thread/start" {
            let config = &frame["wire"]["params"]["config"][CONFIG_KEY];
            ensure!(
                config.is_object(),
                "recorded thread has no MCP fixture configuration"
            );
            return Ok(config.clone());
        }
    }
    bail!("recording has no thread/start")
}

fn valid_token(token: &str) -> bool {
    token
        .strip_prefix(TOKEN_PREFIX)
        .is_some_and(|suffix| suffix.len() == 64 && suffix.bytes().all(|b| b.is_ascii_hexdigit()))
}

fn loopback_mcp(url: &str) -> bool {
    url.strip_prefix("http://127.0.0.1:")
        .and_then(|path| path.strip_suffix("/mcp"))
        .and_then(|port| port.parse::<u16>().ok())
        .is_some_and(|port| port != 0)
}

#[derive(Default)]
pub(super) struct Observation {
    call: Option<String>,
    token: Option<String>,
}

impl Observation {
    pub(super) fn started(&mut self, item: &ThreadItem, report: &mut Value) -> Result<()> {
        if let ThreadItemPayload::McpToolCall {
            id, server, tool, ..
        } = &item.payload
        {
            ensure!(
                server == SERVER && tool == TOOL && !id.is_empty() && self.call.is_none(),
                "unexpected or repeated MCP tool call"
            );
            self.call = Some(id.clone());
            record_receipt(report, json!({"mcp-tool-call": item}));
        }
        Ok(())
    }

    pub(super) fn completed(&mut self, item: &ThreadItem, report: &mut Value) -> Result<()> {
        if let ThreadItemPayload::McpToolCall {
            id,
            server,
            tool,
            status,
            result,
            error,
            ..
        } = &item.payload
        {
            ensure!(
                server == SERVER
                    && tool == TOOL
                    && self.call.as_ref() == Some(id)
                    && *status == McpToolCallStatus::Completed
                    && error.is_none()
                    && self.token.is_none(),
                "missing or unsuccessful matching MCP result"
            );
            let result = result.as_ref().context("missing MCP tool output")?;
            let token = result
                .content
                .first()
                .and_then(|block| block["text"].as_str())
                .filter(|text| valid_token(text))
                .context("missing generated MCP token")?;
            self.token = Some(token.to_owned());
            record_receipt(report, json!({"mcp-tool-result": item}));
        }
        Ok(())
    }

    pub(super) fn check(&self, fixture: &Fixture, prompt: &str, output: &str) -> Result<()> {
        let token = self
            .token
            .as_deref()
            .context("generated MCP token was not observed")?;
        ensure!(
            fixture
                .token
                .as_deref()
                .is_none_or(|expected| expected == token)
                && !prompt.contains(token)
                && output.contains(token),
            "assistant reply did not corroborate the generated MCP token"
        );
        Ok(())
    }
}
