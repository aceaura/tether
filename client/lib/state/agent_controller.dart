import 'dart:async';

import 'package:flutter/foundation.dart';

import '../agent/models.dart';
import '../agent/process_host.dart';
import '../agent/relay.dart';
import '../agent/stdout_parser.dart';
import '../services/agent_binary.dart';
import 'log_source.dart';
import 'state_mirror.dart';

const policyDefine = String.fromEnvironment('TETHER_POLICY');
const autoStartDefine = String.fromEnvironment('TETHER_AUTOSTART');

Duration _clampDur(Duration d, Duration lo, Duration hi) =>
    d < lo ? lo : (d > hi ? hi : d);

class AgentController extends ChangeNotifier implements LogSource {
  AgentController({
    AgentHost? host,
    StateMirror? mirror,
    String? Function()? resolveBinary,
    this.extraEnv = const {},
    bool elevated = false,
  })  : host = host ?? ProcessHost(),
        mirror = mirror ?? StateMirror(tetherHome()),
        _resolveBinary = resolveBinary ?? resolveAgentBinary {
    state.elevated = elevated;
    state.relayPreset = relayDefine.isNotEmpty;
    if (relayDefine.isNotEmpty) state.relay = relayDefine;
    if (policyDefine.isNotEmpty) state.policy = policyDefine;
    _tick = Timer.periodic(const Duration(seconds: 1), (_) => _onTick());
    this.host.lines.listen(_onLine);
    this.host.exits.listen(_onExit);
  }

  final AgentHost host;
  final StateMirror mirror;
  final String? Function() _resolveBinary;
  final Map<String, String> extraEnv;

  /// Unattended start for preset-relay builds (`--dart-define=TETHER_AUTOSTART=true`).
  bool get autoStart => autoStartDefine == 'true' && state.relayPreset;
  final SessionState state = SessionState();
  final List<LogEvent> logs = [];
  @override
  String filter = 'all';
  ConfirmRequest? confirm;
  String? configError;
  String? binaryError;
  ParserContext _ctx = ParserContext();
  Timer? _tick;
  bool _disposed = false;
  bool _restartPending = false;

  @override
  List<LogEvent> get filteredLogs => filter == 'all'
      ? logs
      : logs.where((e) => switch (filter) {
          'cmd' => e.tag == LogTag.cmd || e.tag == LogTag.result,
          'screen' => e.tag == LogTag.screen,
          'input' => e.tag == LogTag.input,
          'warn' => e.tag == LogTag.warn || e.tag == LogTag.err,
          _ => true,
        }).toList();

  bool get live =>
      state.status == SessionStatus.starting ||
      state.status == SessionStatus.pairing ||
      state.status == SessionStatus.retrying ||
      state.status == SessionStatus.paired;

  Duration get pairLeft => state.pairExpiresAt == null
      ? Duration.zero
      : _clampDur(state.pairExpiresAt!.difference(DateTime.now()), Duration.zero, state.pairTtl);

  Duration get ttlLeft => state.startedAt == null
      ? Duration.zero
      : _clampDur(state.ttl - DateTime.now().difference(state.startedAt!), Duration.zero, state.ttl);

  Duration get idleLeft {
    final last = state.lastEventAt ?? state.startedAt;
    if (last == null) return state.idle;
    return _clampDur(state.idle - DateTime.now().difference(last), Duration.zero, state.idle);
  }

  Duration get confirmLeft => confirm == null
      ? Duration.zero
      : _clampDur(confirm!.deadline.difference(DateTime.now()), Duration.zero, const Duration(seconds: 60));

  @override
  void setFilter(String f) {
    filter = f;
    notifyListeners();
  }

  Future<void> start() async {
    configError = null;
    binaryError = null;
    final err = validateRelay(state.relay);
    if (err != null) {
      configError = err;
      notifyListeners();
      return;
    }
    final bin = _resolveBinary();
    if (bin == null) {
      binaryError = '未找到 tether-agent 二进制。${agentBuildHint()}';
      notifyListeners();
      return;
    }
    _ctx = ParserContext();
    state.ttl = StdoutParser.parseGoDuration(state.ttlText);
    state.idle = StdoutParser.parseGoDuration(state.idleText);
    state.pairTtl = StdoutParser.parseGoDuration(state.pairTtlText);
    state.status = SessionStatus.starting;
    state.sid = '';
    state.pairCode = '';
    state.pairExpiresAt = null;
    state.errorText = '';
    state.outBytes = 0;
    state.inBytes = 0;
    state.startedAt = null;
    state.lastEventAt = null;
    confirm = null;
    _add(LogEvent(DateTime.now(), LogTag.relay, 'dialing ${state.relay}'));
    final args = [
      '-relay', state.relay,
      '-mode', state.mode,
      '-policy', state.policy,
      '-ttl', state.ttlText,
      '-idle', state.idleText,
      '-pair-ttl', state.pairTtlText,
      if (state.policy == 'confirm') '-confirm-stdio',
      if (state.name.trim().isNotEmpty) ...['-name', state.name.trim()],
    ];
    try {
      await host.spawn(bin, args, {'TETHER_HOME': mirror.home, ...extraEnv});
    } catch (e) {
      state.status = SessionStatus.error;
      state.errorText = 'spawn 失败: $e';
      _add(LogEvent(DateTime.now(), LogTag.err, 'spawn failed: $e'));
      notifyListeners();
      return;
    }
    state.agentPid = host.pid;
    _sync();
  }

  void stop() {
    if (!live && state.status != SessionStatus.error) return;
    state.status = SessionStatus.stopping;
    confirm = null;
    _add(LogEvent(DateTime.now(), LogTag.relay, 'session stopped by holder'));
    host.kill();
    _sync();
  }

  Future<void> restart() async {
    if (live) {
      _restartPending = true;
      stop();
      return;
    }
    await start();
  }

  void backToConfig() {
    if (live) return;
    state.status = SessionStatus.config;
    confirm = null;
    _sync();
  }

  void allow() => _answer('y');
  void deny() => _answer('n');

  void _answer(String key) {
    final c = confirm;
    if (c == null) return;
    host.writeKey(key);
    _add(LogEvent(DateTime.now(), LogTag.cmd, key == 'y' ? 'confirmed ✓ y' : 'rejected ✗ n'));
    confirm = null;
    _sync();
  }

  void _onLine(HostLine l) {
    final now = DateTime.now();
    final ctx = _ctx;
    ctx.stderr = l.isStderr;
    final out = StdoutParser.parseLine(l.text, ctx, now);
    for (final s in out.signals) {
      switch (s) {
        case PairCodeSignal():
          state.pairCode = s.code;
          state.pairIssuedAt = now;
          state.pairExpiresAt = now.add(state.pairTtl);
          if (state.status == SessionStatus.starting || state.status == SessionStatus.retrying) {
            state.status = SessionStatus.pairing;
          }
        case PairTtlSignal():
          // The agent prints the validity it actually got (relays may clamp).
          state.pairTtl = s.ttl;
          final issued = state.pairIssuedAt;
          if (issued != null) state.pairExpiresAt = issued.add(s.ttl);
        case PairedSignal():
          state.sid = s.sid;
          state.status = SessionStatus.paired;
        case RetrySignal():
          state.status = SessionStatus.retrying;
        case StartSignal():
          state.ttl = s.ttl;
          state.agentVersion = s.agentVersion;
          state.startedAt = now;
          state.mode = s.mode;
        case ModeSignal():
          state.mode = s.mode;
        case ConfirmSignal():
          confirm = ConfirmRequest(s.client, s.cmd, now.add(const Duration(seconds: 60)));
        case ControllerStartSignal():
          break;
        case ByeSignal():
          break;
      }
    }
    for (final e in out.events) {
      _add(e);
    }
    if (out.events.isNotEmpty || out.signals.isNotEmpty) {
      state.lastEventAt = now;
      _sync();
    }
  }

  void _onExit(int code) {
    final restart = _restartPending;
    _restartPending = false;
    if (state.status == SessionStatus.stopping) {
      state.status = SessionStatus.stopped;
    } else if (state.status != SessionStatus.stopped && state.status != SessionStatus.config) {
      state.status = SessionStatus.error;
      state.errorText = 'agent exited code=$code';
      _add(LogEvent(DateTime.now(), LogTag.err, 'agent exited code=$code'));
    }
    confirm = null;
    _sync();
    if (restart) unawaited(start());
  }

  void _onTick() {
    if (_disposed) return;
    final c = confirm;
    if (c != null && DateTime.now().isAfter(c.deadline)) {
      confirm = null;
      _add(LogEvent(DateTime.now(), LogTag.warn, 'confirmation timed out'));
    }
    // The elevated host only learns its pid once the wrapper has written it.
    state.agentPid = host.pid;
    mirror.flushLogs();
    mirror.writeState(state, confirm);
    notifyListeners();
  }

  /// Host-side line for the comm log (platform degradations and the like).
  void note(LogTag tag, String msg) => _add(LogEvent(DateTime.now(), tag, msg));

  void _add(LogEvent e) {
    logs.add(e);
    if (logs.length > 5000) logs.removeRange(0, logs.length - 5000);
    state.outBytes += e.bytesOut;
    state.inBytes += e.bytesIn;
    mirror.queueLog(e);
  }

  void _sync() {
    mirror.flushLogs(force: true);
    mirror.writeState(state, confirm);
    notifyListeners();
  }

  @override
  void dispose() {
    _disposed = true;
    _tick?.cancel();
    host.dispose();
    super.dispose();
  }
}