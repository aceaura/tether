import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';
import 'package:path/path.dart' as p;

import '../agent/models.dart';
import '../agent/relay.dart';
import '../agent/stdout_parser.dart';
import '../services/agent_binary.dart';
import '../services/skill_text.dart';
import 'log_source.dart';
import 'state_mirror.dart';

/// Controller role: pairs with a remote agent through the `tether-control` CLI and
/// mirrors the daemon's audit log, so both ends of a session read the same way.
class ControllerController extends ChangeNotifier implements LogSource {
  ControllerController({
    String? Function()? resolveCli,
    this.extraEnv = const {},
    String? home,
  })  : _resolveCli = resolveCli ?? resolveCliBinary,
        home = home ?? tetherHome() {
    state.relayPreset = relayDefine.isNotEmpty;
    if (relayDefine.isNotEmpty) state.relay = relayDefine;
    _tick = Timer.periodic(const Duration(seconds: 1), (_) => _onTick());
  }

  final String? Function() _resolveCli;
  final Map<String, String> extraEnv;
  final String home;

  final ControllerState state = ControllerState();
  final List<LogEvent> logs = [];
  @override
  String filter = 'all';
  String? configError;
  String? binaryError;

  ParserContext _ctx = ParserContext();
  Timer? _tick;
  bool _disposed = false;
  bool _busy = false;
  int _lsCountdown = 0;
  int _auditOffset = 0;
  bool _tailing = false;
  String _lastLsError = '';

  String get auditPath => p.join(home, 'client-audit.log');

  static final _connected = RegExp(r'^connected: (\S+) \(sid (\S+)\)$', multiLine: true);

  bool get live =>
      state.status == SessionStatus.starting ||
      state.status == SessionStatus.pairing ||
      state.status == SessionStatus.retrying ||
      state.status == SessionStatus.paired;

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

  @override
  void setFilter(String f) {
    filter = f;
    notifyListeners();
  }

  Future<void> start() async {
    configError = null;
    binaryError = null;
    final relay = state.relay.trim();
    if (relay.isNotEmpty) {
      final err = validateRelay(relay);
      if (err != null) {
        configError = err;
        notifyListeners();
        return;
      }
    }
    final code = state.code.trim();
    if (code.isEmpty) {
      configError = '配对码不能为空';
      notifyListeners();
      return;
    }
    final cli = _resolveCli();
    if (cli == null) {
      binaryError = '未找到 tether-control CLI 二进制。${cliBuildHint()}';
      notifyListeners();
      return;
    }

    _ctx = ParserContext();
    state.status = SessionStatus.starting;
    state.errorText = '';
    state.sid = '';
    state.sessionName = '';
    state.host = '';
    state.os = '';
    state.arch = '';
    state.policy = '';
    state.mode = '';
    state.shell = '';
    state.remoteState = '';
    state.ttlLeftSec = 0;
    _lsCountdown = 0;
    _lastLsError = '';
    // Only this session's lines: start reading at the current end of the file.
    _auditOffset = File(auditPath).existsSync() ? File(auditPath).lengthSync() : 0;
    _tailing = true;
    _add(LogEvent(DateTime.now(), LogTag.relay,
        'connecting ${relay.isEmpty ? '(relay from config)' : relay} · code $code'));

    final args = [
      'connect',
      code,
      if (relay.isNotEmpty) ...['--relay', relay],
      if (state.name.trim().isNotEmpty) ...['--name', state.name.trim()],
    ];
    final res = await _run(cli, args, timeout: const Duration(seconds: 90));
    if (res == null) {
      state.status = SessionStatus.error;
      state.errorText = 'connect 超时或无法启动 CLI';
      _add(LogEvent(DateTime.now(), LogTag.err, state.errorText));
      notifyListeners();
      return;
    }
    final out = '${res.stdout}'.trim();
    final err = '${res.stderr}'.trim();
    if (res.exitCode != 0) {
      state.status = SessionStatus.error;
      state.errorText = err.isEmpty ? 'connect exit=${res.exitCode}' : err.split('\n').first;
      _add(LogEvent(DateTime.now(), LogTag.err, 'connect failed exit=${res.exitCode} · $err'));
      notifyListeners();
      return;
    }
    for (final line in const LineSplitter().convert(out)) {
      if (line.trim().isEmpty) continue;
      _add(LogEvent(DateTime.now(), LogTag.relay, line.trim()));
    }
    // The pool can hold several sessions with the same host name, so the sid
    // the connect just handed back is the only safe handle for this session.
    final connected = _connected.firstMatch(out);
    if (connected != null) {
      state.sid = connected.group(2)!;
      state.sessionName = connected.group(1)!;
    }
    state.status = SessionStatus.pairing;
    state.connectedAt = DateTime.now();
    await _pollSessions();
    notifyListeners();
  }

  Future<void> disconnect() async {
    if (!live) return;
    final cli = _resolveCli();
    final target = state.sessionName.isNotEmpty ? state.sessionName : state.sid;
    state.status = SessionStatus.stopping;
    notifyListeners();
    if (cli != null && target.isNotEmpty) {
      final res = await _run(cli, ['disconnect', '--target', target], timeout: const Duration(seconds: 30));
      if (res != null && res.exitCode != 0) {
        _add(LogEvent(DateTime.now(), LogTag.warn, 'disconnect exit=${res.exitCode} · ${res.stderr}'.trim()));
      }
    }
    state.status = SessionStatus.stopped;
    _add(LogEvent(DateTime.now(), LogTag.relay, 'disconnected by controller'));
    notifyListeners();
  }

  void backToConfig() {
    if (live) return;
    state.status = SessionStatus.config;
    notifyListeners();
  }

  Future<void> copySkillText() async {
    final text = buildSkillText(state);
    await Clipboard.setData(ClipboardData(text: text));
    final lines = const LineSplitter().convert(text).length;
    _add(LogEvent(DateTime.now(), LogTag.agent, 'skill 文本已复制到剪贴板（$lines 行）'));
    notifyListeners();
  }

  void _onTick() {
    if (_disposed) return;
    if (_tailing) _tailAudit();
    if (live && --_lsCountdown <= 0) {
      _lsCountdown = 2;
      unawaited(_pollSessions());
    }
    notifyListeners();
  }

  void _tailAudit() {
    final f = File(auditPath);
    if (!f.existsSync()) return;
    final len = f.lengthSync();
    if (len < _auditOffset) {
      _auditOffset = 0; // rotated or truncated
    }
    if (len == _auditOffset) return;
    final raf = f.openSync();
    try {
      raf.setPositionSync(_auditOffset);
      final chunk = raf.readSync(len - _auditOffset);
      final cut = chunk.lastIndexOf(10);
      if (cut < 0) return; // no complete line yet; keep the offset
      _auditOffset += cut + 1;
      final text = utf8.decode(chunk.sublist(0, cut + 1), allowMalformed: true);
      for (final line in const LineSplitter().convert(text)) {
        if (line.trim().isEmpty) continue;
        _onLine(line);
      }
    } finally {
      raf.closeSync();
    }
  }

  void _onLine(String line) {
    final now = DateTime.now();
    final out = StdoutParser.parseLine(line, _ctx, now);
    for (final s in out.signals) {
      switch (s) {
        case ControllerStartSignal():
          // The audit line carries the remote host name; the pool alias from
          // connect is the one the CLI resolves `--target` against.
          if (state.sessionName.isEmpty) state.sessionName = s.name;
          state.host = s.host;
          state.policy = s.policy;
          state.mode = s.mode;
          state.os = s.os;
          state.arch = s.arch;
          if (s.shell.isNotEmpty) state.shell = s.shell;
        case ByeSignal():
          if (state.status != SessionStatus.stopping) {
            state.status = SessionStatus.stopped;
          }
        case PairCodeSignal():
        case PairTtlSignal():
        case PairedSignal():
        case RetrySignal():
        case StartSignal():
        case ModeSignal():
        case ConfirmSignal():
          break;
      }
    }
    for (final e in out.events) {
      _add(e);
    }
  }

  Future<void> _pollSessions() async {
    if (_busy) return;
    final cli = _resolveCli();
    if (cli == null) return;
    _busy = true;
    try {
      final res = await _run(cli, ['ls', '--json'], timeout: const Duration(seconds: 15));
      if (res == null) return;
      if (res.exitCode != 0) {
        final msg = 'ls exit=${res.exitCode} · ${res.stderr}'.trim();
        if (msg != _lastLsError) {
          _lastLsError = msg;
          _add(LogEvent(DateTime.now(), LogTag.warn, msg));
        }
        return;
      }
      _lastLsError = '';
      final raw = jsonDecode('${res.stdout}');
      if (raw is! List) return;
      final sessions = raw.whereType<Map<String, dynamic>>().toList();
      final match = _pick(sessions);
      if (match == null) {
        if (state.status == SessionStatus.paired || state.status == SessionStatus.pairing) {
          state.status = SessionStatus.stopped;
          state.remoteState = '';
          _add(LogEvent(DateTime.now(), LogTag.relay, 'session gone from the pool'));
        }
        return;
      }
      state.sessionName = '${match['name'] ?? state.sessionName}';
      state.sid = '${match['sid'] ?? state.sid}';
      state.os = '${match['os'] ?? state.os}';
      state.arch = '${match['arch'] ?? state.arch}';
      state.policy = '${match['policy'] ?? state.policy}';
      state.mode = '${match['mode'] ?? state.mode}';
      final rec = '${match['shell_recommended'] ?? ''}';
      final def = '${match['shell_default'] ?? ''}';
      if (rec.isNotEmpty || def.isNotEmpty) state.shell = rec.isNotEmpty ? rec : def;
      state.remoteState = '${match['state'] ?? ''}';
      state.ttlLeftSec = (match['ttl_left_sec'] as num?)?.toInt() ?? 0;
      if (state.status == SessionStatus.pairing || state.status == SessionStatus.starting) {
        state.status = SessionStatus.paired;
      }
    } catch (e) {
      _add(LogEvent(DateTime.now(), LogTag.warn, 'ls parse failed: $e'));
    } finally {
      _busy = false;
    }
  }

  Map<String, dynamic>? _pick(List<Map<String, dynamic>> sessions) {
    if (sessions.isEmpty) return null;
    if (state.sid.isNotEmpty) {
      for (final s in sessions) {
        if ('${s['sid']}' == state.sid) return s;
      }
      return null;
    }
    final wanted = state.name.trim().isNotEmpty ? state.name.trim() : state.sessionName;
    if (wanted.isNotEmpty) {
      for (final s in sessions) {
        if ('${s['name']}' == wanted) return s;
      }
    }
    return sessions.length == 1 ? sessions.first : null;
  }

  Future<ProcessResult?> _run(String cli, List<String> args, {required Duration timeout}) async {
    try {
      return await Process.run(cli, args, environment: extraEnv, includeParentEnvironment: true)
          .timeout(timeout);
    } on TimeoutException {
      _add(LogEvent(DateTime.now(), LogTag.warn, '${args.first} timed out after ${timeout.inSeconds}s'));
      return null;
    } catch (e) {
      _add(LogEvent(DateTime.now(), LogTag.err, '${args.first} failed: $e'));
      return null;
    }
  }

  void _add(LogEvent e) {
    logs.add(e);
    if (logs.length > 5000) logs.removeRange(0, logs.length - 5000);
  }

  @override
  void dispose() {
    _disposed = true;
    _tick?.cancel();
    super.dispose();
  }
}
