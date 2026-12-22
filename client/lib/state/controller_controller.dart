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
import '../services/context_text.dart';
import '../services/skill_text.dart';
import 'log_source.dart';
import 'state_mirror.dart';

/// 替换 `Process.run` 的注入点（测试用）；返回 null 表示超时或无法启动。
typedef CliRunner = Future<ProcessResult?> Function(
  String cli,
  List<String> args,
  Duration timeout,
  Map<String, String> environment,
);

/// Controller role: pairs with a remote agent through the `tether-control` CLI and
/// mirrors the daemon's audit log, so both ends of a session read the same way.
///
/// 多会话（Requirement 1.2 / 5.5）：一个实例只管一条控制端会话，绑定一律按
/// sid；审计文件由 sid 派生（`client-audit-<sid8>.log`），因此多条会话的日志
/// 互不混杂。
class ControllerController extends ChangeNotifier implements LogSource {
  ControllerController({
    String? Function()? resolveCli,
    this.extraEnv = const {},
    String? home,
    this.connectTimeoutText = '90s',
    this.runner,
    Duration Function(int attempt)? cooldownBackoff,
    this.maxCooldownRetries = 5,
    DateTime Function()? now,
  }) : _resolveCli = resolveCli ?? resolveCliBinary,
       _cooldownBackoff = cooldownBackoff ?? _defaultCooldownBackoff,
       _now = now ?? DateTime.now,
       home = home ?? tetherHome() {
    state.relayPreset = relayDefine.isNotEmpty;
    if (relayDefine.isNotEmpty) state.relay = relayDefine;
    _tick = Timer.periodic(const Duration(seconds: 1), (_) => _onTick());
  }

  final String? Function() _resolveCli;
  final DateTime Function() _now;
  final Map<String, String> extraEnv;
  final String home;

  /// 测试注入的 CLI 执行器；null 时走真实的 `Process.run`。
  final CliRunner? runner;

  /// 限流冷却退避（可注入）：默认 30s 起指数翻倍，封顶 relay 的 10 分钟配额窗口。
  final Duration Function(int attempt) _cooldownBackoff;

  /// 限流自动重试的次数上限；用尽后落到「异常」，不再无限重试（Requirement 1.8）。
  final int maxCooldownRetries;

  static Duration _defaultCooldownBackoff(int attempt) {
    final nominal = const Duration(seconds: 30) * (1 << attempt.clamp(0, 5));
    return nominal > const Duration(minutes: 10)
        ? const Duration(minutes: 10)
        : nominal;
  }

  /// 连接超时（Go duration 文本，如 `90s` / `2m`）；解析失败时退回 90s。
  String connectTimeoutText;

  final ControllerState state = ControllerState();
  final List<LogEvent> logs = [];
  @override
  String filter = 'all';
  String? configError;
  String? binaryError;

  /// `ls --json` 报告的远端实际模式；[remoteLongKnown] 为 false 表示还没读到。
  bool remoteLong = false;
  bool remoteLongKnown = false;

  /// daemon 标记的失效原因（Requirement 5.3）：会话保留在列表里，不静默删除。
  String invalidReason = '';

  /// 会话模式只由远端 agent 决定；远端还没报告时模式未知。
  bool? get effectiveLong => remoteLongKnown ? remoteLong : null;

  /// 长期会话没有到期（`ttl_left_sec = -1`）。
  bool get remoteNoExpiry => state.ttlLeftSec < 0;

  DateTime? _ttlSampledAt;

  /// 最近一次远端样本的本地剩余值；下一轮 `ls` 回来前按实际经过时间递减。
  Duration get ttlLeft {
    final sampledAt = _ttlSampledAt;
    if (state.ttlLeftSec <= 0 || sampledAt == null) {
      return Duration(seconds: state.ttlLeftSec);
    }
    final left = state.ttlLeftSec - _now().difference(sampledAt).inSeconds;
    return Duration(seconds: left > 0 ? left : 0);
  }

  ParserContext _ctx = ParserContext();
  Timer? _tick;
  bool _disposed = false;
  bool _busy = false;
  int _lsCountdown = 0;
  int _auditOffset = 0;
  bool _tailing = false;
  String _tailPath = '';
  DateTime? _tailStartedAt;
  bool _auditMissingWarned = false;
  String _lastLsError = '';
  String _lastInvalidReason = '';
  String? _skillManual;
  Timer? _retryTimer;
  int _cooldownAttempt = 0;

  static const _reasonKeys = [
    'invalid_reason',
    'failure_reason',
    'close_reason',
    'dead_reason',
    'error',
  ];

  /// sid 的前 8 位：daemon 的每会话审计文件名与桌面端展示都用它。
  static String sid8(String sid) => sid.length <= 8 ? sid : sid.substring(0, 8);

  /// 每条会话的审计文件由 sid 派生（Requirement 5.1）；还没有 sid 时只能指向
  /// daemon 级的 `client-audit.log`，而它不属于任何一条会话（此时不 tail）。
  String get auditPath => p.join(
    home,
    state.sid.isEmpty
        ? 'client-audit.log'
        : 'client-audit-${sid8(state.sid)}.log',
  );

  /// 展示用的 sid 前 8 位（已配对时）。
  String get sidShort => sid8(state.sid);

  static final _connected = RegExp(
    r'^connected: (\S+) \(sid (\S+)\)$',
    multiLine: true,
  );

  bool get live =>
      state.status == SessionStatus.starting ||
      state.status == SessionStatus.pairing ||
      state.status == SessionStatus.retrying ||
      state.status == SessionStatus.paired;

  @override
  List<LogEvent> get filteredLogs => filter == 'all'
      ? logs
      : logs
            .where(
              (e) => switch (filter) {
                'cmd' => e.tag == LogTag.cmd || e.tag == LogTag.result,
                'screen' => e.tag == LogTag.screen,
                'input' => e.tag == LogTag.input,
                'warn' => e.tag == LogTag.warn || e.tag == LogTag.err,
                _ => true,
              },
            )
            .toList();

  @override
  void setFilter(String f) {
    filter = f;
    notifyListeners();
  }

  Future<void> start() async {
    final previousSid = state.sid.trim();
    if (previousSid.isNotEmpty && await attach(previousSid)) return;

    configError = null;
    binaryError = null;
    _retryTimer?.cancel();
    _retryTimer = null;
    state.cooldownUntil = null;
    state.cooldownReason = '';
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
    state.mode = '';
    state.shell = '';
    state.remoteState = '';
    state.ttlLeftSec = 0;
    _ttlSampledAt = null;
    _lsCountdown = 0;
    _lastLsError = '';
    _lastInvalidReason = '';
    invalidReason = '';
    remoteLong = false;
    remoteLongKnown = false;
    // 拿到 sid 之前不 tail：审计文件由 sid 派生，connect 期间还没有这条会话的文件。
    _tailing = false;
    _add(
      LogEvent(
        DateTime.now(),
        LogTag.relay,
        'connecting ${relay.isEmpty ? '(relay from config)' : relay} · code $code',
      ),
    );

    final args = [
      'connect',
      code,
      if (relay.isNotEmpty) ...['--relay', relay],
      if (state.name.trim().isNotEmpty) ...['--name', state.name.trim()],
    ];
    final res = await _run(cli, args, timeout: _connectTimeout());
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
      // relay 限流 / 认证窗口：这条会话退避后自动重试，不无限快速重试，也不
      // 影响其他会话（Requirement 1.8）。
      final detail = err.isEmpty ? out : err;
      if (_isQuotaFailure('$err\n$out')) {
        _enterCooldown(detail.isEmpty ? 'relay 限流' : detail.split('\n').first);
        return;
      }
      state.status = SessionStatus.error;
      state.errorText = err.isEmpty
          ? 'connect exit=${res.exitCode}'
          : err.split('\n').first;
      _add(
        LogEvent(
          DateTime.now(),
          LogTag.err,
          'connect failed exit=${res.exitCode} · $err',
        ),
      );
      notifyListeners();
      return;
    }
    for (final line in const LineSplitter().convert(out)) {
      if (line.trim().isEmpty) continue;
      _add(LogEvent(DateTime.now(), LogTag.relay, line.trim()));
    }
    // 会话池里可能有同名会话，connect 交回的 sid 是这条会话唯一安全的句柄；
    // 没有 sid 就无法绑定，直接判错（不再按名称或「唯一会话」回落）。
    final connected = _connected.firstMatch(out);
    if (connected == null) {
      state.status = SessionStatus.error;
      state.errorText = 'connect 未返回 sid，无法按 sid 绑定会话';
      _add(LogEvent(DateTime.now(), LogTag.err, state.errorText));
      notifyListeners();
      return;
    }
    state.sid = connected.group(2)!;
    state.sessionName = connected.group(1)!;
    _cooldownAttempt = 0;
    state.cooldownUntil = null;
    state.cooldownReason = '';
    _beginTail();
    state.status = SessionStatus.pairing;
    state.connectedAt = DateTime.now();
    await _pollSessions();
    notifyListeners();
  }

  /// 重新接管 daemon 会话池里仍然存在的会话（Requirement 1.7）：不重新配对、
  /// 不消耗 relay 配对配额，绑定一律按 sid。返回是否成功接上。
  Future<bool> attach(String sid) async {
    configError = null;
    binaryError = null;
    final want = sid.trim();
    if (want.isEmpty) {
      configError = 'sid 不能为空';
      notifyListeners();
      return false;
    }
    final cli = _resolveCli();
    if (cli == null) {
      binaryError = '未找到 tether-control CLI 二进制。${cliBuildHint()}';
      notifyListeners();
      return false;
    }
    _ctx = ParserContext();
    _retryTimer?.cancel();
    _retryTimer = null;
    _cooldownAttempt = 0;
    state.cooldownUntil = null;
    state.cooldownReason = '';
    state.sid = want;
    state.errorText = '';
    state.remoteState = '';
    state.ttlLeftSec = 0;
    _ttlSampledAt = null;
    _lsCountdown = 0;
    _lastLsError = '';
    _lastInvalidReason = '';
    invalidReason = '';
    remoteLong = false;
    remoteLongKnown = false;
    state.status = SessionStatus.pairing;
    state.connectedAt ??= DateTime.now();
    _add(
      LogEvent(DateTime.now(), LogTag.relay, 're-attaching session sid $want'),
    );
    _beginTail();
    await _pollSessions();
    notifyListeners();
    return state.status == SessionStatus.paired ||
        state.status == SessionStatus.pairing;
  }

  Future<void> disconnect({bool force = false}) async {
    if (!live && !force) return;
    _retryTimer?.cancel();
    _retryTimer = null;
    _cooldownAttempt = 0;
    state.cooldownUntil = null;
    state.cooldownReason = '';
    final cli = _resolveCli();
    final target = state.sessionName.isNotEmpty ? state.sessionName : state.sid;
    state.status = SessionStatus.stopping;
    notifyListeners();
    if (cli != null && target.isNotEmpty) {
      final res = await _run(cli, [
        'disconnect',
        '--target',
        target,
      ], timeout: const Duration(seconds: 30));
      if (res != null && res.exitCode != 0) {
        _add(
          LogEvent(
            DateTime.now(),
            LogTag.warn,
            'disconnect exit=${res.exitCode} · ${res.stderr}'.trim(),
          ),
        );
      }
    }
    _tailing = false;
    state.status = SessionStatus.stopped;
    _add(LogEvent(DateTime.now(), LogTag.relay, 'disconnected by controller'));
    notifyListeners();
  }

  /// 重启与启动共用同一入口：优先接管已有 sid，接管不到再使用配对码。
  Future<void> restart() async {
    if (live) await disconnect();
    await start();
  }

  void backToConfig() {
    if (live) return;
    _tailing = false;
    state.status = SessionStatus.config;
    notifyListeners();
  }

  Future<void> copySkillText() async {
    final manual = _skillManual ??= await loadSkillManual();
    final text = buildSkillText(
      state,
      manual,
      cliPath: _resolveCli(),
      home: home,
    );
    await Clipboard.setData(ClipboardData(text: text));
    final lines = const LineSplitter().convert(text).length;
    _add(LogEvent(DateTime.now(), LogTag.agent, 'skill 文本已复制到剪贴板（$lines 行）'));
    notifyListeners();
  }

  Future<void> copySessionName() async {
    final handle = state.sessionName.isNotEmpty ? state.sessionName : state.sid;
    if (handle.isEmpty) return;
    await Clipboard.setData(ClipboardData(text: handle));
    _add(LogEvent(DateTime.now(), LogTag.agent, '会话名已复制到剪贴板：$handle'));
    notifyListeners();
  }

  Future<void> copyContextText() async {
    final text = buildContextText(state, cliPath: _resolveCli(), home: home);
    await Clipboard.setData(ClipboardData(text: text));
    final lines = const LineSplitter().convert(text).length;
    _add(LogEvent(DateTime.now(), LogTag.agent, '会话上下文已复制到剪贴板（$lines 行）'));
    notifyListeners();
  }

  void _onTick() {
    if (_disposed) return;
    if (_tailing) _tailAudit();
    if ((live || _tailing) && --_lsCountdown <= 0) {
      _lsCountdown = 2;
      unawaited(_pollSessions());
    }
    notifyListeners();
  }

  Duration _connectTimeout() {
    final d = StdoutParser.parseGoDuration(connectTimeoutText.trim());
    return d > Duration.zero ? d : const Duration(seconds: 90);
  }

  /// relay 限流 / 认证窗口的 CLI 失败输出（Requirement 1.8）。
  static bool _isQuotaFailure(String text) =>
      text.contains('rate_limited') || text.contains('unauthenticated');

  /// 进入冷却：显示冷却提示并按退避计划自动重连；重试次数用尽后落到「异常」。
  void _enterCooldown(String detail) {
    final attempt = _cooldownAttempt++;
    if (attempt >= maxCooldownRetries) {
      state.status = SessionStatus.error;
      state.cooldownUntil = null;
      state.cooldownReason = '';
      state.errorText = 'relay 限流，已自动重试 $maxCooldownRetries 次仍被拒绝：$detail';
      _add(LogEvent(DateTime.now(), LogTag.err, state.errorText));
      notifyListeners();
      return;
    }
    final wait = _cooldownBackoff(attempt);
    state.status = SessionStatus.retrying;
    state.cooldownReason = detail;
    state.cooldownUntil = DateTime.now().add(wait);
    state.errorText = 'relay 限流，冷却 ${wait.inSeconds}s 后自动重试';
    _add(
      LogEvent(
        DateTime.now(),
        LogTag.warn,
        'relay 限流/认证窗口：冷却 ${wait.inSeconds}s 后自动重试 · $detail',
      ),
    );
    _retryTimer?.cancel();
    _retryTimer = Timer(wait, () {
      _retryTimer = null;
      if (_disposed || state.status != SessionStatus.retrying) return;
      unawaited(start());
    });
    notifyListeners();
  }

  /// 从这条会话自己的审计文件开头读起（文件由 daemon 按 sid 建，只含这条会话）。
  void _beginTail() {
    _tailPath = auditPath;
    _auditOffset = 0;
    _auditMissingWarned = false;
    _tailStartedAt = DateTime.now();
    _tailing = true;
  }

  void _tailAudit() {
    final path = auditPath;
    if (path != _tailPath) {
      _tailPath = path;
      _auditOffset = 0;
    }
    final f = File(path);
    if (!f.existsSync()) {
      // daemon 还没建出这条会话的审计文件：会话本身继续，只提示一次（Requirement
      // 「daemon 审计文件不可用 → 降级为 [warn]」）。
      final started = _tailStartedAt;
      if (!_auditMissingWarned &&
          started != null &&
          DateTime.now().difference(started).inSeconds >= 5) {
        _auditMissingWarned = true;
        _add(
          LogEvent(
            DateTime.now(),
            LogTag.warn,
            '未找到该会话的审计文件 ${p.basename(path)}；日志只显示状态',
          ),
        );
      }
      return;
    }
    final len = f.lengthSync();
    if (len < _auditOffset) {
      _auditOffset = 0; // rotated or truncated
    }
    if (len == _auditOffset) return;
    final want = len - _auditOffset;
    final take = want > _maxChunk ? _maxChunk : want;
    final raf = f.openSync();
    try {
      raf.setPositionSync(_auditOffset);
      final chunk = raf.readSync(take);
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

  static const _maxChunk = 1 << 20; // 一次最多读 1 MiB，避免接管长会话时爆内存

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
          break;
        case CooldownSignal():
          state.cooldownReason = s.reason;
          state.cooldownUntil = now.add(s.wait);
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
      final res = await _run(cli, [
        'ls',
        '--json',
      ], timeout: const Duration(seconds: 15));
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
      final sessions = _sessionsOf(jsonDecode('${res.stdout}'));
      final match = _pick(sessions);
      if (match == null) {
        // 只把这一条会话标记为已停止，其他会话不受影响（Requirement 5.5）。
        if (state.status == SessionStatus.paired ||
            state.status == SessionStatus.pairing) {
          state.status = SessionStatus.stopped;
          state.remoteState = '';
          _tailing = false;
          _add(
            LogEvent(
              DateTime.now(),
              LogTag.relay,
              'session sid ${state.sid.isEmpty ? '?' : state.sid} gone from the pool',
            ),
          );
        }
        return;
      }
      state.sessionName = '${match['name'] ?? state.sessionName}';
      state.sid = '${match['sid'] ?? state.sid}';
      state.os = '${match['os'] ?? state.os}';
      state.arch = '${match['arch'] ?? state.arch}';
      state.mode = '${match['mode'] ?? state.mode}';
      final rec = '${match['shell_recommended'] ?? ''}';
      final def = '${match['shell_default'] ?? ''}';
      if (rec.isNotEmpty || def.isNotEmpty) {
        state.shell = rec.isNotEmpty ? rec : def;
      }
      state.remoteState = '${match['state'] ?? ''}';
      final ttl = (match['ttl_left_sec'] as num?)?.toInt() ?? 0;
      state.ttlLeftSec = ttl;
      _ttlSampledAt = _now();
      // 会话模式以远端 agent 报告的为准（Requirement 3.9）；长期会话约定
      // `ttl_left_sec = -1` 表示无到期。
      if (match.containsKey('long')) {
        remoteLong = match['long'] == true;
        remoteLongKnown = true;
      } else if (ttl < 0) {
        remoteLong = true;
        remoteLongKnown = true;
      }
      final reason = _reasonOf(match);
      if (reason != _lastInvalidReason) {
        _lastInvalidReason = reason;
        invalidReason = reason;
        if (reason.isNotEmpty) {
          _add(
            LogEvent(DateTime.now(), LogTag.warn, 'session invalid: $reason'),
          );
        }
      }
      if (invalidReason.isNotEmpty) {
        // 失效会话保留在列表里（附原因），不静默删除（Requirement 5.3）。
        state.errorText = '会话已失效：$invalidReason';
        if (state.status != SessionStatus.stopping) {
          state.status = SessionStatus.error;
        }
        return;
      }
      switch (state.remoteState) {
        case 'OFFLINE':
          state.errorText = '远端会话已离线';
          if (state.status != SessionStatus.stopping) {
            state.status = SessionStatus.stopped;
          }
          _tailing = false;
        case 'STALE':
          state.errorText = '远端心跳已过期，等待恢复';
          if (state.status != SessionStatus.stopping) {
            state.status = SessionStatus.retrying;
          }
        case 'ONLINE':
        case '':
          if (state.status == SessionStatus.pairing ||
              state.status == SessionStatus.starting ||
              state.status == SessionStatus.retrying) {
            state.status = SessionStatus.paired;
            state.errorText = '';
            state.cooldownUntil = null;
            state.cooldownReason = '';
          }
      }
    } catch (e) {
      _add(LogEvent(DateTime.now(), LogTag.warn, 'ls parse failed: $e'));
    } finally {
      _busy = false;
    }
  }

  /// `ls --json` 输出的是数组；容忍 `{ "sessions": [...] }` 包裹。
  static List<Map<String, dynamic>> _sessionsOf(Object? raw) {
    final list = switch (raw) {
      final List l => l,
      final Map m => m['sessions'],
      _ => null,
    };
    if (list is! List) return const [];
    return list.whereType<Map<String, dynamic>>().toList();
  }

  /// 失效原因字段名以 daemon 实现为准，这里按候选键容错读取。
  static String _reasonOf(Map<String, dynamic> m) {
    for (final k in _reasonKeys) {
      final v = m[k];
      if (v is String && v.trim().isNotEmpty) return v.trim();
    }
    final invalid = m['invalid'];
    if (invalid is String && invalid.trim().isNotEmpty) return invalid.trim();
    if (invalid == true) return '会话已失效';
    return '';
  }

  /// 严格按 sid 绑定：同名旧会话不得抢绑定（Requirement 5.5）。
  Map<String, dynamic>? _pick(List<Map<String, dynamic>> sessions) {
    final sid = state.sid;
    if (sid.isEmpty) return null;
    for (final s in sessions) {
      if ('${s['sid']}' == sid) return s;
    }
    return null;
  }

  Future<ProcessResult?> _run(
    String cli,
    List<String> args, {
    required Duration timeout,
  }) async {
    final environment = {...extraEnv, 'TETHER_HOME': home};
    final injected = runner;
    if (injected != null) return injected(cli, args, timeout, environment);
    try {
      return await Process.run(
        cli,
        args,
        environment: environment,
        includeParentEnvironment: true,
      ).timeout(timeout);
    } on TimeoutException {
      _add(
        LogEvent(
          DateTime.now(),
          LogTag.warn,
          '${args.first} timed out after ${timeout.inSeconds}s',
        ),
      );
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
    _retryTimer?.cancel();
    _retryTimer = null;
    _tick?.cancel();
    super.dispose();
  }
}
