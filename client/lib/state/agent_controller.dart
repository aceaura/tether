import 'dart:async';
import 'dart:io';

import 'package:flutter/foundation.dart';

import '../agent/models.dart';
import '../agent/process_host.dart';
import '../agent/relay.dart';
import '../agent/stdout_parser.dart';
import '../services/agent_binary.dart';
import 'log_source.dart';
import 'state_mirror.dart';

const autoStartDefine = String.fromEnvironment('TETHER_AUTOSTART');

Duration _clampDur(Duration d, Duration lo, Duration hi) =>
    d < lo ? lo : (d > hi ? hi : d);

class AgentController extends ChangeNotifier implements LogSource {
  AgentController({
    AgentHost? host,
    AgentHost? elevatedHost,
    StateMirror? mirror,
    String? agentHome,
    String? Function()? resolveBinary,
    this.extraEnv = const {},
    this.long = false,
  })  : host = host ?? ProcessHost(),
        elevatedHost = elevatedHost,
        mirror = mirror ?? StateMirror(tetherHome()),
        _agentHomeDir = agentHome,
        _resolveBinary = resolveBinary ?? resolveAgentBinary {
    state.relayPreset = relayDefine.isNotEmpty;
    if (relayDefine.isNotEmpty) state.relay = relayDefine;
    _tick = Timer.periodic(const Duration(seconds: 1), (_) => _onTick());
    this.host.lines.listen(_onLine);
    this.host.exits.listen(_onExit);
    elevatedHost?.lines.listen(_onLine);
    elevatedHost?.exits.listen(_onExit);
  }

  final AgentHost host;

  /// Host used when the holder picks 管理员; null when elevation is unavailable.
  final AgentHost? elevatedHost;
  final StateMirror mirror;
  final String? _agentHomeDir;
  final String? Function() _resolveBinary;
  final Map<String, String> extraEnv;

  /// 长期会话（Requirement 3.2 / 3.4）：argv 带 `-long` 且不传 `-ttl` / `-idle`。
  /// 省略时退回 `mirror.home`，单会话调用方行为不变。
  String get agentHome => _agentHomeDir ?? mirror.home;

  /// 会话模式：true = 长期（自动重连、不设 TTL / 空闲超时），false = 临时。
  bool long;

  /// Unattended start for preset-relay builds (`--dart-define=TETHER_AUTOSTART=true`).
  bool get autoStart => autoStartDefine == 'true' && state.relayPreset;
  final SessionState state = SessionState();
  final List<LogEvent> logs = [];
  @override
  String filter = 'all';
  String? configError;
  String? binaryError;
  ParserContext _ctx = ParserContext();
  Timer? _tick;
  bool _disposed = false;
  bool _restartPending = false;
  late AgentHost _activeHost = host;

  /// This process' own privilege, captured the first time a session starts
  /// (main writes the probe result into [SessionState.elevated] before that).
  bool _selfElevated = false;
  bool _selfElevatedKnown = false;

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
    state.cooldownUntil = null;
    state.cooldownReason = '';
    // PRIVILEGE decides which host runs this one session; an already elevated
    // process needs no second prompt, so it stays on the piped host.
    if (!_selfElevatedKnown) {
      _selfElevated = state.elevated;
      _selfElevatedKnown = true;
    }
    final wantAdmin = state.privilege == 'admin';
    final elevated = elevatedHost;
    final useElevatedHost = wantAdmin && elevated != null && !_selfElevated;
    _activeHost = useElevatedHost ? elevated : host;
    state.elevated = wantAdmin || _selfElevated;
    _add(LogEvent(DateTime.now(), LogTag.relay, 'dialing ${state.relay}'));
    // 长期模式不设 TTL / 空闲超时（Requirement 3.2）：只带 `-long`，不传 `-ttl` / `-idle`。
    final args = [
      '-relay', state.relay,
      '-mode', state.mode,
      if (long) '-long',
      if (!long) ...['-ttl', state.ttlText, '-idle', state.idleText],
      '-pair-ttl', state.pairTtlText,
      if (state.name.trim().isNotEmpty) ...['-name', state.name.trim()],
    ];
    try {
      Directory(agentHome).createSync(recursive: true);
    } catch (_) {
      // 会话目录由 agent 自己兜底创建；这里失败不阻止启动。
    }
    try {
      await _activeHost.spawn(bin, args, {'TETHER_HOME': agentHome, ...extraEnv});
    } catch (e) {
      state.status = SessionStatus.error;
      state.errorText = 'spawn 失败: $e';
      _add(LogEvent(DateTime.now(), LogTag.err, 'spawn failed: $e'));
      notifyListeners();
      return;
    }
    state.agentPid = _activeHost.pid;
    _sync();
  }

  void stop() {
    if (!live && state.status != SessionStatus.error) return;
    state.status = SessionStatus.stopping;
    _add(LogEvent(DateTime.now(), LogTag.relay, 'session stopped by holder'));
    _activeHost.kill();
    _sync();
  }

  /// 没有子进程可等退出码时（恢复出来的会话、进程已退出）直接落到「已停止」。
  void markStopped() {
    if (live) return;
    state.status = SessionStatus.stopped;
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
          state.cooldownUntil = null;
          state.cooldownReason = '';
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
          state.cooldownUntil = null;
          state.cooldownReason = '';
        case RetrySignal():
          state.status = SessionStatus.retrying;
        case CooldownSignal():
          // relay 限流：这条会话退避到窗口之后再试，UI 显示冷却提示
          // （Requirement 1.8）；其他会话不受影响。
          state.status = SessionStatus.retrying;
          state.cooldownReason = s.reason;
          state.cooldownUntil = now.add(s.wait);
        case StartSignal():
          state.ttl = s.ttl;
          state.agentVersion = s.agentVersion;
          state.startedAt = now;
          state.mode = s.mode;
          state.cooldownUntil = null;
          state.cooldownReason = '';
        case ModeSignal():
          state.mode = s.mode;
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
    _sync();
    if (restart) unawaited(start());
  }

  void _onTick() {
    if (_disposed) return;
    // The elevated host only learns its pid once the wrapper has written it.
    state.agentPid = _activeHost.pid;
    mirror.flushLogs();
    mirror.writeState(state, long: long);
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
    mirror.writeState(state, long: long);
    notifyListeners();
  }

  @override
  void dispose() {
    _disposed = true;
    _tick?.cancel();
    host.dispose();
    elevatedHost?.dispose();
    super.dispose();
  }
}