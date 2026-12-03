import { spawn } from 'node:child_process';
import { once } from 'node:events';
import { createInterface } from 'node:readline';

export class RPCError extends Error {
    constructor(code) {
        super('ACP request failed with code ' + code);
        this.code = code;
    }
}

export class Peer {
    #child;
    #closed;
    #nextID = 0;
    #pending = new Map();
    #failure;
    #turn;
    #observing;
    #closing = false;
    #load;

    constructor(command, cwd) {
        this.#child = spawn(command.command, command.args, {
            cwd, stdio: ['pipe', 'pipe', 'inherit'],
        });
        // Capture spawn errors and finish only when the supervisor's stdio closes.
        this.#child.on('error', error => this.#fail(error));
        this.#child.stdin.on('error', error => this.#fail(error));
        this.#closed = once(this.#child, 'close');
        this.#closed.catch(() => {});
        const input = createInterface({ input: this.#child.stdout, crlfDelay: Infinity });
        input.on('line', line => {
            try {
                this.#receive(JSON.parse(line));
            } catch (error) {
                this.#fail(error);
            }
        });
        input.on('close', () => {
            if (this.#pending.size) this.#fail(new Error('peer EOF with pending ACP requests'));
        });
    }

    #fail(error) {
        this.#failure ??= error;
        for (const { reject } of this.#pending.values()) reject(this.#failure);
        this.#pending.clear();
    }

    #send(fields, callback) {
        if (this.#failure) throw this.#failure;
        this.#child.stdin.write(JSON.stringify({ jsonrpc: '2.0', ...fields }) + '\n', callback);
    }

    request(method, params, { onSend, onWritten, onResponse } = {}) {
        if (this.#closing) return Promise.reject(new Error('ACP peer is closed'));
        const id = ++this.#nextID;
        return new Promise((resolve, reject) => {
            this.#pending.set(id, { resolve, reject, method, onResponse });
            try {
                onSend?.(id);
                this.#send({ id, method, params }, onWritten && (error => {
                    if (error) this.#fail(error);
                    else onWritten(id);
                }));
            } catch (error) {
                this.#fail(error);
            }
        });
    }

    #receive(frame) {
        if (frame.jsonrpc !== '2.0') throw new Error('peer frame lacks JSON-RPC 2.0');
        const { id, method, params, result, error } = frame;
        if (!method) {
            const pending = this.#pending.get(id);
            if (!pending) throw new Error('unexpected ACP response ID');
            pending.onResponse?.(frame);
            this.#pending.delete(id);
            if (pending.method === 'session/prompt' && this.#turn) this.#turn.finished = true;
            if (error && Number.isInteger(error.code)) pending.reject(new RPCError(error.code));
            else if (error) pending.reject(new Error('invalid ACP error response'));
            else pending.resolve(result);
            return;
        }
        if (method === 'session/update') {
            if (this.#load) {
                if (params.sessionId !== this.#load.sessionId) throw new Error('unexpected history session identity');
                this.#load.updates.push(params.update);
                return;
            }
            this.#observing?.(params);
            this.onSessionUpdate?.(params);
            if (!this.#turn) return;
            if (params.sessionId !== this.#turn.sessionId) throw new Error('unexpected update session identity');
            const update = params.update;
            if (update.sessionUpdate === 'agent_message_chunk' && update.content?.type === 'text') {
                this.#turn.text += update.content.text;
                if (update.content.text.trim() && this.#turn.onProgress && !this.#turn.finished) {
                    const { onProgress } = this.#turn;
                    this.#turn.onProgress = undefined;
                    onProgress();
                }
                this.#turn.onText?.(update.content.text, this.#turn.tools);
                if (this.#turn.cancel && !this.#turn.cancelled) {
                    this.#send({ method: 'session/cancel', params: { sessionId: this.#turn.sessionId } });
                    this.#turn.cancelled = true;
                }
            }
            if (update.sessionUpdate === 'tool_call' || update.sessionUpdate === 'tool_call_update') {
                const previous = this.#turn.tools.get(update.toolCallId);
                this.#turn.tools.set(update.toolCallId, { ...previous, ...update });
                this.#turn.onToolUpdate?.(update);
            }
            this.#turn.onUpdate?.(update);
            return;
        }
        if (id === undefined) return;
        const turn = this.#turn;
        if (!turn || turn.answered || turn.answerPending || (params.sessionId !== undefined && params.sessionId !== turn.sessionId)) {
            throw new Error('unexpected ACP reverse request ' + method);
        }
        if (method === 'session/request_permission' && turn.decision) {
            if (turn.checkPermission) turn.checkPermission(params.toolCall);
            const choice = params.options.find(option => option.kind === turn.decision);
            if (!choice) throw new Error('recorded permission menu omits ' + turn.decision);
            if (turn.validatePermission) turn.validatePermission(params.toolCall);
            turn.permission = { requestId: id, toolCall: params.toolCall, optionId: choice.optionId };
            const answer = () => {
                if (this.#turn !== turn) throw new Error('prompt ended before the permission answer');
                this.#send({ id, result: { outcome: { outcome: 'selected', optionId: choice.optionId } } });
                turn.answered = true;
            };
            const pending = turn.onPermission?.({ id, params, choice });
            if (pending) {
                turn.answerPending = true;
                pending.then(answer).catch(error => this.#fail(error));
            } else {
                answer();
            }
            return;
        } else if (method === 'elicitation/create' && turn.answerForm) {
            const content = turn.answerForm(params);
            this.#send({ id, result: { action: 'accept', content } });
            turn.answerTextOffset = turn.text.length;
        } else if (method === 'elicitation/create' && turn.answer) {
            const choices = params.requestedSchema?.properties?.q1?.oneOf;
            const choice = choices?.find(option => option.title === turn.answer);
            if (!choice) throw new Error('recorded form omits the selected color');
            this.#send({ id, result: { action: 'accept', content: { q1: choice.const } } });
        } else {
            throw new Error('unexpected ACP reverse request ' + method);
        }
        turn.answered = true;
    }

    observeUpdates(handler) {
        if (this.#observing) throw new Error('ACP updates already have an observer');
        this.#observing = handler;
        return () => { this.#observing = undefined; };
    }

    async prompt(sessionId, input, options = {}) {
        const prompt = typeof input === 'string' ? [{ type: 'text', text: input }] : input;
        const turn = { sessionId, text: '', tools: new Map(), ...options };
        this.#turn = turn;
        try {
            const result = await this.request('session/prompt', { sessionId, prompt });
            return { ...turn, stopReason: result.stopReason };
        } finally {
            this.#turn = undefined;
        }
    }

    async load(sessionId, cwd) {
        const load = { sessionId, updates: [] };
        this.#load = load;
        try {
            const result = await this.request('session/load', { cwd, sessionId, mcpServers: [] });
            if (Object.hasOwn(result, 'sessionId') && result.sessionId !== sessionId) throw new Error('wrong loaded session identity');
            return load.updates;
        } finally {
            this.#load = undefined;
        }
    }

    async close() {
        if (!this.#closing) {
            this.#closing = true;
            this.#child.stdin.end();
        }
        const [code, signal] = await this.#closed;
        if (this.#failure) throw this.#failure;
        if (code !== 0 || signal !== null) throw new Error('Replay peer did not exit cleanly');
        return { code, signal };
    }
}
