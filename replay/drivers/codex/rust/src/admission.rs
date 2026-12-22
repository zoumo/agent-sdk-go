use std::fs::File;
use std::io::{BufRead, BufReader};

use anyhow::{Context, Result, bail, ensure};
use codex_app_server_protocol::{
    JSONRPCRequest, RequestId, ServerNotification, ThreadItemPayload, TurnStatus, UserInput,
};
use codex_app_server_remote_client::{AppServerEvent, RemoteAppServerClient};
use serde_json::{Value, json};

use crate::{Plan, Runtime, record_receipt, request, run_connection, start_turn};

mod mcp;

pub(crate) fn case_spec(id: &str) -> Option<(&'static str, &'static str, usize)> {
    Some(match id {
        "SDK-CASE-043" => ("SDK-US-008", "main-history-read", 2),
        "SDK-CASE-044" => ("SDK-US-001", "ordinary-resume", 2),
        "SDK-CASE-045" => ("SDK-US-006", "additional-system-prompt", 2),
        "SDK-CASE-046" => ("SDK-US-002", "mcp-stdio", 1),
        "SDK-CASE-047" => ("SDK-US-002", "mcp-streamable-http", 1),
        "SDK-CASE-065" => ("SDK-US-007", "execution-failure", 1),
        _ => return None,
    })
}

pub(crate) fn enabled(plan: &Plan) -> bool {
    case_spec(&plan.case_id).is_some()
        || (plan.case_id == "SDK-CASE-031" && plan.scenario["parameters"]["coreStop"] == true)
}

pub(crate) async fn send_only(
    client: &mut RemoteAppServerClient,
    plan: &Plan,
    thread: &str,
    report: &mut Value,
) -> Result<()> {
    let start = start_turn(client, 2, thread, &plan.prompts[0]).await?;
    let turn = start.turn.id.clone();
    ensure!(!turn.is_empty(), "missing first turn ID");
    record_receipt(report, json!({"input-submitted": start}));
    let mut sent = false;
    loop {
        match notification(client).await? {
            ServerNotification::ItemStarted(progress)
                if !sent
                    && progress.thread_id == thread
                    && progress.turn_id == turn
                    && !matches!(progress.item.payload, ThreadItemPayload::UserMessage { .. }) =>
            {
                let text = &plan.prompts[1];
                record_receipt(report, json!({"action-progress": progress}));
                client
                    .write_request(JSONRPCRequest {
                        id: RequestId::Integer(3),
                        method: "turn/start".into(),
                        params: Some(json!({
                            "threadId": thread,
                            "input": [{"type": "text", "text": text}]
                        })),
                        trace: None,
                    })
                    .await
                    .context("write complete supplemental input")?;
                sent = true;
                report["inputs"] = json!(2);
                record_receipt(
                    report,
                    json!({"supplemental-written": {"threadId": thread, "text": text}}),
                );
            }
            ServerNotification::TurnCompleted(done)
                if done.thread_id == thread && done.turn.id == turn =>
            {
                ensure!(sent, "first turn completed before the progress barrier");
                return Ok(());
            }
            _ => (),
        }
    }
}

// Frozen ordinary-resume captures predate explicit effort on thread/resume.
fn resume_effort(runtime: &Runtime) -> Result<Option<Value>> {
    if !runtime.replay {
        return Ok(Some(json!("medium")));
    }
    let raw = File::open(runtime.raw.join("raw.jsonl"))?;
    for line in BufReader::new(raw).lines() {
        let frame: Value = serde_json::from_str(&line?)?;
        if frame["direction"] == "c2s" && frame["wire"]["method"] == "thread/resume" {
            let config = &frame["wire"]["params"]["config"];
            return Ok(config.get("model_reasoning_effort").cloned());
        }
    }
    bail!("recording has no thread/resume")
}

pub(crate) async fn run(
    runtime: &Runtime,
    plan: &Plan,
    workspace: &std::path::Path,
    report: &mut Value,
) -> Result<()> {
    let effort = if plan.case_id == "SDK-CASE-044" {
        resume_effort(runtime)?
    } else {
        None
    };
    let mut fixture = mcp::Fixture::prepare(runtime, plan).await?;
    let result = run_connection(runtime, "main", report, async |client, report| {
        exercise(client, plan, workspace, fixture.as_ref(), effort, report).await
    })
    .await;
    if let Some(fixture) = fixture.as_mut() {
        let stopped = fixture.stop().await;
        if result.is_ok() {
            stopped?;
            fixture.verify_call()?;
            report["mcpFixtureClosed"] = json!(true);
        }
    }
    let (thread, _, handle) = result?;
    if plan.case_id == "SDK-CASE-031" {
        ensure!(
            handle.is_closed(),
            "Core connection remained open after shutdown"
        );
        for (id, method) in [
            (100, "initialize"),
            (101, "thread/start"),
            (102, "thread/resume"),
        ] {
            let result = handle
                .request_json_rpc(JSONRPCRequest {
                    id: RequestId::Integer(id),
                    method: method.into(),
                    params: Some(json!({"threadId": thread})),
                    trace: None,
                })
                .await;
            ensure!(result.is_err(), "closed Core dispatched {method}");
        }
        report["coreStop"] =
            json!({"connectionClosed": true, "peerReaped": true, "postStopRejected": true});
    }
    Ok(())
}

async fn exercise(
    client: &mut RemoteAppServerClient,
    plan: &Plan,
    workspace: &std::path::Path,
    fixture: Option<&mcp::Fixture>,
    effort: Option<Value>,
    report: &mut Value,
) -> Result<String> {
    let mut flow = Flow {
        client,
        report,
        next_id: 1,
    };
    let instructions = &plan.scenario["parameters"]["additionalSystemPrompt"];
    let open_instruction = instructions["open"].as_str();
    let resume_instruction = instructions["resume"].as_str();
    if plan.case_id == "SDK-CASE-045" {
        ensure!(
            matches!((open_instruction, resume_instruction), (Some(a), Some(b)) if !a.trim().is_empty() && !b.trim().is_empty() && a != b),
            "missing or identical additional system instructions"
        );
    }
    let mut options =
        json!({"cwd": workspace, "approvalPolicy": "never", "sandbox": "danger-full-access"});
    if !plan.model.is_empty() {
        options["model"] = json!(plan.model);
    }
    let execution_failure = plan.case_id == "SDK-CASE-065";
    if execution_failure {
        ensure!(
            plan.model == "group/free-worker" && plan.prompts[0] == "Reply only TEST065.",
            "Codex failure plan differs from the loopback model or prompt"
        );
    }
    let (thread, opened) = flow
        .attach(options.clone(), None, open_instruction, fixture)
        .await?;
    if execution_failure {
        ensure!(
            opened["model"] == plan.model && opened["modelProvider"] == "fixture065",
            "Codex did not open the loopback model"
        );
        flow.failed_turn(&thread, &plan.prompts[0]).await?;
        flow.refresh_terminals(&thread).await?;
        flow.detach(&thread).await?;
        return Ok(thread);
    }
    let first = flow.turn(&thread, &plan.prompts[0], fixture).await?;
    match plan.case_id.as_str() {
        "SDK-CASE-031" => {
            flow.detach(&thread).await?;
            flow.read_thread(&thread).await?;
            flow.report["sessionClose"] =
                json!({"unsubscribed": true, "coreAvailableAfterClose": true});
        }
        "SDK-CASE-043" => {
            let second = flow.turn(&thread, &plan.prompts[1], None).await?;
            ensure!(first.id != second.id, "history setup reused a turn");
            check_text(&first.text, "quartz")?;
            check_text(&second.text, "indigo")?;
            flow.detach(&thread).await?;
            flow.check_history(&thread, &plan.prompts, [&first, &second])
                .await?;
        }
        "SDK-CASE-044" | "SDK-CASE-045" => {
            let instructions_case = plan.case_id == "SDK-CASE-045";
            check_text(
                &first.text,
                if instructions_case {
                    "CEDAR_OPEN_045"
                } else {
                    "Ready"
                },
            )?;
            flow.detach(&thread).await?;
            if flow.probes_terminals() {
                flow.read_thread(&thread).await?;
            }
            if let Some(effort) = effort {
                options["config"]["model_reasoning_effort"] = effort;
            }
            let (resumed, _) = flow
                .attach(options, Some(&thread), resume_instruction, None)
                .await?;
            ensure!(
                resumed == thread,
                "native resume returned a different thread"
            );
            if let Some(instruction) = resume_instruction {
                flow.rpc(
                    "thread/inject_items",
                    json!({
                        "threadId": thread,
                        "items": [{"type": "message", "role": "developer",
                                   "content": [{"type": "input_text", "text": instruction}]}],
                    }),
                )
                .await?;
            }
            flow.refresh_terminals(&thread).await?;
            let second = flow.turn(&thread, &plan.prompts[1], None).await?;
            ensure!(first.id != second.id, "resume reused the setup turn");
            check_text(
                &second.text,
                if instructions_case {
                    "WILLOW_RESUME_045"
                } else {
                    "marble-river-617"
                },
            )?;
            flow.detach(&thread).await?;
        }
        "SDK-CASE-046" | "SDK-CASE-047" => flow.detach(&thread).await?,
        _ => bail!("unknown Codex admission case"),
    }
    Ok(thread)
}

fn check_text(text: &str, expected: &str) -> Result<()> {
    ensure!(
        text.trim() == expected,
        "assistant result did not match expected text"
    );
    Ok(())
}

fn is_model_failure(message: &str) -> bool {
    // App server relays the response body as JSON, without the HTTP status.
    serde_json::from_str::<Value>(message).is_ok_and(|response| {
        let error = &response["error"];
        error["message"] == "fixture065_model_rejected"
            && error["type"] == "invalid_request_error"
            && error["code"] == "invalid_request"
    })
}

struct Flow<'a> {
    client: &'a mut RemoteAppServerClient,
    report: &'a mut Value,
    next_id: i64,
}

struct TurnResult {
    id: String,
    text: String,
}

impl Flow<'_> {
    // Match the unified adapter's automatic discovery on experimental connections.
    fn probes_terminals(&self) -> bool {
        let Some(version) = self.client.server_version() else {
            return false;
        };
        let mut parts = version.split('.').map(str::parse::<u32>);
        match (parts.next(), parts.next(), parts.next(), parts.next()) {
            (Some(Ok(major)), Some(Ok(minor)), Some(Ok(patch)), None) => {
                (major, minor, patch) >= (0, 177, 3)
            }
            _ => false,
        }
    }

    async fn refresh_terminals(&mut self, thread: &str) -> Result<()> {
        if self.probes_terminals() {
            let response = self
                .rpc(
                    "thread/backgroundTerminals/list",
                    json!({"threadId": thread}),
                )
                .await?;
            ensure!(
                response["data"].as_array().is_some_and(Vec::is_empty)
                    && response["nextCursor"].is_null(),
                "unexpected background work in an isolated admission thread"
            );
        }
        Ok(())
    }

    fn id(&mut self) -> i64 {
        let id = self.next_id;
        self.next_id += 1;
        id
    }

    async fn rpc(&mut self, method: &str, params: Value) -> Result<Value> {
        let id = self.id();
        let result = request(self.client, id, method, params.clone()).await?;
        record_receipt(
            self.report,
            json!({(method): {"params": params, "result": result}}),
        );
        Ok(result)
    }

    async fn attach(
        &mut self,
        mut options: Value,
        resume: Option<&str>,
        instruction: Option<&str>,
        fixture: Option<&mcp::Fixture>,
    ) -> Result<(String, Value)> {
        let id = self.id();
        let config: Value = request(
            self.client,
            id,
            "config/read",
            json!({"cwd": options["cwd"]}),
        )
        .await?;
        ensure!(
            config["config"].is_object(),
            "native config/read returned no configuration"
        );
        if let Some(key) = multi_agent_default(&config["config"]["features"]["multi_agent_v2"]) {
            options["config"][key] = json!(true);
        }
        if let Some(fixture) = fixture {
            options["config"][mcp::CONFIG_KEY] = fixture.config.clone();
        }
        if let Some(instruction) = instruction {
            options["developerInstructions"] = json!(instruction);
        }
        let method = if let Some(thread) = resume {
            options["threadId"] = json!(thread);
            options["excludeTurns"] = json!(true);
            "thread/resume"
        } else {
            "thread/start"
        };
        let result = self.rpc(method, options).await?;
        let thread = result["thread"]["id"]
            .as_str()
            .filter(|id| !id.is_empty())
            .context("missing thread ID")?;
        ensure!(
            result["thread"]["ephemeral"] == false,
            "thread did not persist"
        );
        Ok((thread.to_owned(), result))
    }

    async fn detach(&mut self, thread: &str) -> Result<()> {
        let response = self
            .rpc("thread/unsubscribe", json!({"threadId": thread}))
            .await?;
        ensure!(
            response["status"] == "unsubscribed",
            "native thread did not detach"
        );
        Ok(())
    }

    async fn read_thread(&mut self, thread: &str) -> Result<()> {
        let response = self
            .rpc(
                "thread/read",
                json!({"threadId": thread, "includeTurns": false}),
            )
            .await?;
        ensure!(
            response["thread"]["id"] == thread,
            "read returned a different thread"
        );
        Ok(())
    }

    async fn check_history(
        &mut self,
        thread: &str,
        prompts: &[String],
        turns: [&TurnResult; 2],
    ) -> Result<()> {
        self.read_thread(thread).await?;
        let response = self
            .rpc(
                "thread/items/list",
                json!({"threadId": thread, "sortDirection": "asc"}),
            )
            .await?;
        let data = response["data"]
            .as_array()
            .context("missing saved history items")?;
        let mut messages = Vec::new();
        for entry in data {
            let item = &entry["item"];
            match item["type"].as_str() {
                Some("userMessage") => {
                    let content = item["content"]
                        .as_array()
                        .context("missing saved user input")?;
                    ensure!(
                        content.len() == 1 && content[0]["type"] == "text",
                        "unexpected saved user content"
                    );
                    messages.push((&entry["turnId"], "user", &content[0]["text"]));
                }
                Some("agentMessage") => {
                    messages.push((&entry["turnId"], "assistant", &item["text"]))
                }
                _ => (),
            }
        }
        let expected = [
            (&turns[0].id, "user", &prompts[0]),
            (&turns[0].id, "assistant", &turns[0].text),
            (&turns[1].id, "user", &prompts[1]),
            (&turns[1].id, "assistant", &turns[1].text),
        ];
        ensure!(
            messages.len() == expected.len()
                && messages.iter().zip(expected).all(
                    |(&(turn, role, text), (want_turn, want_role, want_text))| turn
                        == want_turn.as_str()
                        && role == want_role
                        && text == want_text.as_str()
                ),
            "saved user and assistant messages differed from live order or contents"
        );
        Ok(())
    }

    async fn failed_turn(&mut self, thread: &str, prompt: &str) -> Result<()> {
        let id = self.id();
        let submitted = start_turn(self.client, id, thread, prompt).await?;
        let turn = submitted.turn.id.clone();
        ensure!(!turn.is_empty(), "missing failure turn ID");
        increment(self.report, "inputs");
        record_receipt(self.report, json!({"input-submitted": submitted}));
        let mut started = false;
        let mut input_observed = false;
        let mut failed = false;
        loop {
            match notification(self.client).await? {
                ServerNotification::TurnStarted(event) => {
                    ensure!(
                        !started
                            && event.thread_id == thread
                            && event.turn.id == turn
                            && event.turn.status == TurnStatus::InProgress,
                        "unexpected native failure start"
                    );
                    started = true;
                    record_receipt(self.report, json!({"turn/started": event}));
                }
                ServerNotification::ItemCompleted(event) => {
                    if let ThreadItemPayload::UserMessage { content, .. } = &event.item.payload {
                        ensure!(
                            started
                                && !input_observed
                                && !failed
                                && event.thread_id == thread
                                && event.turn_id == turn
                                && matches!(content.as_slice(), [UserInput::Text { text, .. }] if text == prompt),
                            "native user message differs from the started failure turn"
                        );
                        input_observed = true;
                        record_receipt(self.report, json!({"failure-input": event}));
                    }
                }
                ServerNotification::Error(event) => {
                    ensure!(
                        input_observed
                            && !failed
                            && event.thread_id == thread
                            && event.turn_id == turn
                            && !event.will_retry
                            && is_model_failure(&event.error.message),
                        "execution did not emit the matching non-retryable native error"
                    );
                    failed = true;
                    record_receipt(self.report, json!({"error": event}));
                }
                ServerNotification::TurnCompleted(event) => {
                    ensure!(
                        started
                            && failed
                            && event.thread_id == thread
                            && event.turn.id == turn
                            && event.turn.status == TurnStatus::Failed
                            && event
                                .turn
                                .error
                                .as_ref()
                                .is_some_and(|error| is_model_failure(&error.message)),
                        "native failure did not complete the started turn"
                    );
                    record_receipt(self.report, json!({"turn/completed": event}));
                    increment(self.report, "results");
                    return Ok(());
                }
                _ => (),
            }
        }
    }

    async fn turn(
        &mut self,
        thread: &str,
        prompt: &str,
        fixture: Option<&mcp::Fixture>,
    ) -> Result<TurnResult> {
        let id = self.id();
        let accepted = start_turn(self.client, id, thread, prompt).await?;
        let turn = accepted.turn.id.clone();
        ensure!(!turn.is_empty(), "missing turn ID");
        increment(self.report, "inputs");
        record_receipt(self.report, json!({"input-submitted": accepted}));
        let mut text = String::new();
        let mut mcp = mcp::Observation::default();
        loop {
            match notification(self.client).await? {
                ServerNotification::ItemStarted(event)
                    if event.thread_id == thread && event.turn_id == turn =>
                {
                    if fixture.is_some() {
                        mcp.started(&event.item, self.report)?;
                    }
                }
                ServerNotification::ItemCompleted(event)
                    if event.thread_id == thread && event.turn_id == turn =>
                {
                    if let ThreadItemPayload::AgentMessage { text: output, .. } =
                        &event.item.payload
                    {
                        text.clone_from(output);
                    }
                    if fixture.is_some() {
                        mcp.completed(&event.item, self.report)?;
                    }
                }
                ServerNotification::TurnCompleted(event) if event.thread_id == thread => {
                    ensure!(
                        event.turn.id == turn
                            && event.turn.status == TurnStatus::Completed
                            && event.turn.error.is_none(),
                        "unexpected or unsuccessful turn completion"
                    );
                    ensure!(!text.trim().is_empty(), "missing assistant reply");
                    if let Some(fixture) = fixture {
                        mcp.check(fixture, prompt, &text)?;
                    }
                    record_receipt(self.report, json!({"turn/completed": event}));
                    increment(self.report, "results");
                    self.refresh_terminals(thread).await?;
                    return Ok(TurnResult { id: turn, text });
                }
                _ => (),
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::is_model_failure;

    #[test]
    fn checks_the_model_error_envelope() {
        let expected = r#"{"error":{"message":"fixture065_model_rejected","type":"invalid_request_error","code":"invalid_request"}}"#;
        assert!(is_model_failure(expected));
        for unexpected in [
            expected.replace(
                "fixture065_model_rejected",
                "unrelated_fixture065_model_rejected_temporary",
            ),
            expected.replace("invalid_request_error", "server_error"),
            expected.replace(r#""invalid_request""#, r#""different_code""#),
            format!("503: {expected}"),
            format!("{expected} trailing text"),
            "fixture065_model_rejected".into(),
        ] {
            assert!(!is_model_failure(&unexpected), "{unexpected}");
        }
    }
}

fn increment(report: &mut Value, field: &str) {
    report[field] = json!(report[field].as_u64().unwrap_or(0) + 1);
}

fn multi_agent_default(value: &Value) -> Option<&'static str> {
    match value {
        Value::Null => Some("features.multi_agent_v2"),
        Value::Object(fields) if fields.get("enabled").is_none_or(Value::is_null) => {
            Some("features.multi_agent_v2.enabled")
        }
        _ => None,
    }
}

async fn notification(client: &mut RemoteAppServerClient) -> Result<ServerNotification> {
    loop {
        match client.next_event().await {
            Some(AppServerEvent::ServerNotification(event)) => return Ok(*event),
            Some(AppServerEvent::Disconnected { message }) => bail!("{message}"),
            Some(AppServerEvent::ServerRequest(_)) => {
                bail!("unexpected server request in Codex admission")
            }
            Some(_) => (),
            None => bail!("connection closed while waiting for native events"),
        }
    }
}
