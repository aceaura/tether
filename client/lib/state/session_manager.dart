import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:math';

import 'package:flutter/foundation.dart';
import 'package:path/path.dart' as p;

import '../agent/elevated_host.dart';
import '../agent/models.dart';
import '../agent/process_host.dart';
import '../agent/relay.dart';
import '../agent/stdout_parser.dart';
import '../services/agent_binary.dart' as bins;
import 'agent_controller.dart';
import 'controller_controller.dart';
import 'log_source.dart';
import 'state_mirror.dart';

/// `sessions.json` 的结构版本；只增字段时保持 1。
const sessionsFileVersion = 1;

SessionStatus _statusFromName(String name) => SessionStatus.values
    .firstWhere((s) => s.name == name, orElse: () => SessionStatus.stopped);

/// 会话清单里的一条会话（被控端与控制端混排）。
///
/// 运行期控制器实例 [agent] / [controller] 由 [SessionManager] 创建并挂上；
/// 其余字段是 `sessions.json` 里持久化的内容。
class SessionEntry {
  SessionEntry({
    required this.id,
    required this.role,
    this.name = '',
    this.relay = '',
    this.mode = 'shell',
    this.privilege = 'user',
    this.long = false,
    this.ttlText = '2h',
    this.idleText = '15m',
    this.pairTtlText = '5m',
    this.connectTimeoutText = '90s',
    DateTime? createdAt,
    this.lastStatus = 'config',
    this.sid = '',
  }) : createdAt = createdAt ?? DateTime.now();

  /// 短随机 ID，同时是每会话目录名与状态镜像前缀。
  String id;

  /// 被控端（agent）或控制端（controller）。
  final ClientRole role;

  /// 显示名 / 会话别名。
  String name;
  String relay;

  /// 被控端：shell / gui。控制端留空。
  String mode;

  /// 被控端：user / admin。控制端留空。
  String privilege;

  /// 会话模式：true = 长期，false = 临时。
  bool long;
  String ttlText;
  String idleText;
  String pairTtlText;

  /// 控制端的连接超时（Go duration 文本）。
  String connectTimeoutText;
  final DateTime createdAt;

  /// 上次状态（`SessionStatus.name`），应用重启后用于恢复展示。
  String lastStatus;

  /// 已配对时的 sid（控制端按它重新接管会话池里的会话）。
  String sid;

  /// 运行期控制器；未创建时为 null（[SessionManager] 会按需补齐）。
  AgentController? agent;
  ControllerController? controller;

  bool get isAgent => role == ClientRole.agent;

  /// 详情区的日志源（两种角色读起来一样）。
  LogSource? get logSource => agent ?? controller;

  bool get live => agent?.live ?? controller?.live ?? false;

  SessionStatus get status {
    final a = agent;
    if (a != null) return a.state.status;
    final c = controller;
    if (c != null) return c.state.status;
    return _statusFromName(lastStatus);
  }

  /// 展示用的 sid 前 8 位（已配对时）。
  String get sidShort => ControllerController.sid8(sid);

  /// relay 限流冷却截止时间（Requirement 1.8 的冷却提示）；没有冷却时为 null。
  DateTime? get cooldownUntil => agent?.state.cooldownUntil ?? controller?.state.cooldownUntil;

  /// 会话模式以远端 agent 报告的为准（控制端）；被控端就是自己选的。
  bool get effectiveLong => isAgent ? long : (controller?.effectiveLong ?? long);

  /// 运行时长（存活会话）；已停止的会话为 0。
  Duration get uptime {
    final a = agent;
    if (a != null) {
      final started = a.state.startedAt;
      if (a.live && started != null) return DateTime.now().difference(started);
      return Duration.zero;
    }
    final c = controller;
    if (c != null) {
      final connected = c.state.connectedAt;
      if (c.live && connected != null) return DateTime.now().difference(connected);
    }
    return Duration.zero;
  }

  Map<String, dynamic> toJson() => {
        'id': id,
        'role': role.name,
        'name': name,
        'relay': relay,
        'mode': mode,
        'privilege': privilege,
        'long': long,
        'ttlText': ttlText,
        'idleText': idleText,
        'pairTtlText': pairTtlText,
        'connectTimeoutText': connectTimeoutText,
        'createdAt': createdAt.toUtc().toIso8601String(),
        'lastStatus': lastStatus,
        'sid': sid,
      };

  factory SessionEntry.fromJson(Map<String, dynamic> j) => SessionEntry(
        id: '${j['id'] ?? ''}',
        role: '${j['role']}' == ClientRole.controller.name
            ? ClientRole.controller
            : ClientRole.agent,
        name: '${j['name'] ?? ''}',
        relay: '${j['relay'] ?? ''}',
        mode: '${j['mode'] ?? ''}',
        privilege: '${j['privilege'] ?? ''}',
        long: j['long'] == true,
        ttlText: '${j['ttlText'] ?? ''}',
        idleText: '${j['idleText'] ?? ''}',
        pairTtlText: '${j['pairTtlText'] ?? ''}',
        connectTimeoutText: '${j['connectTimeoutText'] ?? ''}',
        createdAt: DateTime.tryParse('${j['createdAt'] ?? ''}')?.toLocal(),
        lastStatus: '${j['lastStatus'] ?? 'stopped'}',
        sid: '${j['sid'] ?? ''}',
      );
}

/// 一个 desktop 同时管理多个被控端会话与多个控制端会话（Requirement 1）。
///
/// - 被控端会话：每条一个 `tether-agent` 子进程，`TETHER_HOME=<home>/agents/<id>`、
///   `StateMirror(home, prefix: 'ui-<id>')`、`ElevatedHost(<home>/elevated/<id>)`。
/// - 控制端会话：共享一个 daemon，每条按 sid 绑定，审计文件 `client-audit-<sid8>.log`。
/// - 清单持久化在 `<home>/sessions.json`（tmp + rename 原子写）。
class SessionManager extends ChangeNotifier {
  SessionManager({
    String? home,
    this.selfElevated = false,
    String? Function()? resolveAgentBinary,
    String? Function()? resolveCliBinary,
    AgentHost Function()? hostFactory,
    AgentHost Function(String dir)? elevatedHostFactory,
    this.extraEnv = const {},
    Random? random,
  })  : home = home ?? tetherHome(),
        _resolveAgent = resolveAgentBinary ?? bins.resolveAgentBinary,
        _resolveCli = resolveCliBinary ?? bins.resolveCliBinary,
        _hostFactory = hostFactory ?? ProcessHost.new,
        _elevatedHostFactory = elevatedHostFactory ?? ElevatedHost.new,
        _random = random ?? _defaultRandom();

  /// TETHER_HOME 根目录（默认 `~/.tether`）。
  final String home;

  /// 本进程自身是否已提权（`probeElevated()` 的结果）；已提权时不再弹第二次授权框。
  final bool selfElevated;

  /// 传给每个子进程 / CLI 的附加环境变量。
  final Map<String, String> extraEnv;

  final String? Function() _resolveAgent;
  final String? Function() _resolveCli;
  final AgentHost Function() _hostFactory;
  final AgentHost Function(String dir) _elevatedHostFactory;
  final Random _random;

  final List<SessionEntry> _sessions = [];
  final Map<String, VoidCallback> _listeners = {};
  Future<void> _persistChain = Future<void>.value();
  bool _disposed = false;

  /// 最近一次写 `sessions.json` 失败的原因（成功时为 null）。
  String? persistError;

  static Random _defaultRandom() {
    try {
      return Random.secure();
    } catch (_) {
      return Random();
    }
  }

  // ── 路径 ────────────────────────────────────────────────────────────────

  String get sessionsPath => p.join(home, 'sessions.json');

  /// 被控端会话隔离 home（Requirement 6.1）。
  String agentHome(String id) => p.join(home, 'agents', id);

  /// 提权包装脚本目录（Requirement 6.3）。
  String elevatedDir(String id) => p.join(home, 'elevated', id);

  /// 每会话状态镜像前缀（Requirement 6.2）。
  String statePrefix(String id) => 'ui-$id';

  // ── 查询 ────────────────────────────────────────────────────────────────

  List<SessionEntry> get sessions => List.unmodifiable(_sessions);

  SessionEntry? byId(String id) {
    for (final e in _sessions) {
      if (e.id == id) return e;
    }
    return null;
  }

  SessionEntry? bySid(String sid) {
    final want = sid.trim();
    if (want.isEmpty) return null;
    for (final e in _sessions) {
      if (e.sid == want) return e;
    }
    return null;
  }

  int get liveCount => _sessions.where((e) => e.live).length;

  bool get anyLive => _sessions.any((e) => e.live);

  /// 最严重状态：异常 > 重连中 > 等待配对 / 连接中 > 已配对 > 停止中 / 已停止
  /// （Requirement 6.5 的窗口标题与托盘 tooltip 用）。
  SessionStatus get worstStatus {
    var worst = SessionStatus.config;
    for (final e in _sessions) {
      final s = e.status;
      if (_severity(s) > _severity(worst)) worst = s;
    }
    return worst;
  }

  static int _severity(SessionStatus s) => switch (s) {
        SessionStatus.error => 5,
        SessionStatus.retrying => 4,
        SessionStatus.pairing => 3,
        SessionStatus.starting => 3,
        SessionStatus.paired => 2,
        SessionStatus.stopping => 1,
        SessionStatus.stopped => 1,
        SessionStatus.config => 0,
      };

  /// 创建页默认沿用上一次使用的参数（Requirement 6.4）。
  SessionEntry? get lastAgent {
    for (var i = _sessions.length - 1; i >= 0; i--) {
      if (_sessions[i].isAgent) return _sessions[i];
    }
    return null;
  }

  SessionEntry? get lastController {
    for (var i = _sessions.length - 1; i >= 0; i--) {
      if (!_sessions[i].isAgent) return _sessions[i];
    }
    return null;
  }

  // ── 校验（创建页先用它们给出提示，createXxx 再兜底一次） ─────────────────

  static String? validateAgent({
    required String relay,
    String mode = 'shell',
    String privilege = 'user',
    bool long = false,
    String ttlText = '2h',
    String idleText = '15m',
    String pairTtlText = '5m',
  }) {
    final r = validateRelay(relay);
    if (r != null) return r;
    if (mode != 'shell' && mode != 'gui') return 'MODE 只能是 shell 或 gui';
    if (privilege != 'user' && privilege != 'admin') return 'PRIVILEGE 只能是 user 或 admin';
    if (!long) {
      if (_dur(ttlText) <= Duration.zero) return 'TTL 格式应如 2h / 90m / 3600s';
      if (_dur(idleText) <= Duration.zero) return '空闲超时格式应如 15m / 90s';
    }
    if (_dur(pairTtlText) <= Duration.zero) return '配对码有效期格式应如 5m';
    return null;
  }

  static String? validateController({
    required String code,
    String relay = '',
    String connectTimeoutText = '90s',
  }) {
    if (code.trim().isEmpty) return '配对码不能为空';
    if (relay.trim().isNotEmpty) {
      final r = validateRelay(relay);
      if (r != null) return r;
    }
    if (_dur(connectTimeoutText) <= Duration.zero) return '连接超时格式应如 90s / 2m';
    return null;
  }

  static Duration _dur(String s) => StdoutParser.parseGoDuration(s.trim());

  // ── 创建 ────────────────────────────────────────────────────────────────

  /// 新建一条被控端会话（只建条目与运行期控制器，**不 spawn**；用 [start] 启动）。
  SessionEntry createAgent({
    String? id,
    String name = '',
    required String relay,
    String mode = 'shell',
    String privilege = 'user',
    bool long = false,
    String ttlText = '2h',
    String idleText = '15m',
    String pairTtlText = '5m',
  }) {
    final err = validateAgent(
      relay: relay,
      mode: mode,
      privilege: privilege,
      long: long,
      ttlText: ttlText,
      idleText: idleText,
      pairTtlText: pairTtlText,
    );
    if (err != null) throw ArgumentError(err);
    final e = SessionEntry(
      id: _freeId(id),
      role: ClientRole.agent,
      name: name.trim(),
      relay: relay.trim(),
      mode: mode,
      privilege: privilege,
      long: long,
      ttlText: ttlText.trim(),
      idleText: idleText.trim(),
      pairTtlText: pairTtlText.trim(),
      connectTimeoutText: '',
      lastStatus: SessionStatus.config.name,
    );
    _sessions.add(e);
    _attachRuntime(e);
    unawaited(persist());
    notifyListeners();
    return e;
  }

  /// 新建一条控制端会话（只建条目与运行期控制器，**不 connect**；用 [start] 配对）。
  SessionEntry createController({
    String? id,
    String name = '',
    required String code,
    String relay = '',
    bool long = false,
    String connectTimeoutText = '90s',
    String sid = '',
  }) {
    final err = validateController(
      code: code,
      relay: relay,
      connectTimeoutText: connectTimeoutText,
    );
    if (err != null) throw ArgumentError(err);
    final e = SessionEntry(
      id: _freeId(id),
      role: ClientRole.controller,
      name: name.trim(),
      relay: relay.trim(),
      mode: '',
      privilege: '',
      long: long,
      ttlText: '',
      idleText: '',
      pairTtlText: '',
      connectTimeoutText: connectTimeoutText.trim(),
      lastStatus: SessionStatus.config.name,
      sid: sid.trim(),
    );
    _sessions.add(e);
    _attachRuntime(e);
    e.controller!.state.code = code.trim();
    unawaited(persist());
    notifyListeners();
    return e;
  }

  // ── 动作（只作用于这一条会话） ───────────────────────────────────────────

  Future<void> start(String id) async {
    final e = byId(id);
    if (e == null) return;
    _attachRuntime(e);
    if (e.isAgent) {
      await e.agent!.start();
    } else {
      await e.controller!.start();
    }
    _sync(e);
  }

  Future<void> stop(String id) async {
    final e = byId(id);
    if (e == null) return;
    _attachRuntime(e);
    if (e.isAgent) {
      final a = e.agent!;
      // 恢复出来的会话没有子进程可等退出码，直接落到「已停止」。
      if (a.live) {
        a.stop();
      } else {
        a.markStopped();
      }
    } else {
      await e.controller!.disconnect();
    }
    _sync(e);
  }

  Future<void> restart(String id) async {
    final e = byId(id);
    if (e == null) return;
    _attachRuntime(e);
    if (e.isAgent) {
      await e.agent!.restart();
    } else {
      await e.controller!.restart();
    }
    _sync(e);
  }

  /// 从清单移除一条会话（Requirement 1.4）：先停 / 断开，再释放运行期实例。
  /// [purgeFiles] 为 true 时一并删除该会话自己的 `<home>/agents/<id>` 与
  /// `<home>/elevated/<id>`（都是该会话独占目录，不碰共享目录）。
  Future<void> remove(String id, {bool purgeFiles = false}) async {
    final e = byId(id);
    if (e == null) return;
    if (e.isAgent) {
      final a = e.agent;
      if (a != null) {
        if (a.live) {
          a.stop();
        } else {
          a.markStopped();
        }
      }
    } else {
      // force：已停止 / 失效的会话也要从 daemon 会话池里摘掉。
      await e.controller?.disconnect(force: true);
    }
    _detachRuntime(e);
    _sessions.remove(e);
    if (purgeFiles) {
      for (final dir in [agentHome(e.id), elevatedDir(e.id)]) {
        try {
          final d = Directory(dir);
          if (d.existsSync()) d.deleteSync(recursive: true);
        } catch (_) {
          // 目录清理失败不影响清单
        }
      }
    }
    await persist();
    notifyListeners();
  }

  /// 按 sid 重新接管 daemon 会话池里仍在的控制端会话（Requirement 1.7）：
  /// 不重新配对、不消耗配对配额。[entryId] 省略时按 sid 找条目。
  /// 返回接上的条目；没有匹配条目或接管失败时返回 null。
  Future<SessionEntry?> attachBySid(String sid, {String? entryId}) async {
    final want = sid.trim();
    if (want.isEmpty) return null;
    final e = entryId != null ? byId(entryId) : bySid(want);
    if (e == null || e.isAgent) return null;
    _attachRuntime(e);
    e.sid = want;
    final ok = await e.controller!.attach(want);
    _sync(e);
    return ok ? e : null;
  }

  // ── 持久化 ──────────────────────────────────────────────────────────────

  /// 原子写 `<home>/sessions.json`（tmp + rename）。
  ///
  /// 多条会话的状态可能同时变化，写入必须串行，否则两次写会抢同一个 tmp 文件。
  Future<void> persist() {
    final next = _persistChain.then((_) => _writeManifest());
    _persistChain = next.then<void>((_) {}, onError: (Object _) {});
    return next;
  }

  Future<void> _writeManifest() async {
    final data = {
      'version': sessionsFileVersion,
      'updatedAt': DateTime.now().toUtc().toIso8601String(),
      'sessions': [for (final e in _sessions) e.toJson()],
    };
    final text = const JsonEncoder.withIndent('  ').convert(data);
    try {
      Directory(home).createSync(recursive: true);
      final tmp = File('$sessionsPath.tmp');
      await tmp.writeAsString(text, flush: true);
      await tmp.rename(sessionsPath);
      persistError = null;
    } catch (e) {
      persistError = '$e';
    }
  }

  /// 从 `sessions.json` 恢复会话清单（Requirement 1.6）：长期被控端会话自动重新
  /// 启动并保留原模式；临时会话与控制端会话保持「已停止」且不自动连接。
  Future<void> restore({bool autoStartLong = true}) async {
    final f = File(sessionsPath);
    if (!f.existsSync()) return;
    List<SessionEntry> loaded;
    try {
      loaded = _entriesOf(jsonDecode(await f.readAsString()));
    } catch (_) {
      return; // 清单损坏时按空清单启动，不影响新建会话
    }
    for (final e in loaded) {
      if (e.id.isEmpty) e.id = _freeId(null);
      if (_sessions.any((x) => x.id == e.id)) continue;
      _sessions.add(e);
      _attachRuntime(e);
      _applyRestoredStatus(e);
    }
    if (autoStartLong) {
      for (final e in _sessions) {
        if (!e.isAgent || !e.long) continue;
        await e.agent!.start();
        _sync(e);
      }
    }
    notifyListeners();
  }

  static List<SessionEntry> _entriesOf(Object? raw) {
    final list = switch (raw) {
      final List l => l,
      final Map m => m['sessions'],
      _ => null,
    };
    if (list is! List) return const [];
    return [
      for (final item in list)
        if (item is Map) SessionEntry.fromJson(item.map((k, v) => MapEntry('$k', v))),
    ];
  }

  /// 重启后没有任何进程在跑：除「异常」外一律落到「已停止」（Requirement 1.6：
  /// 临时会话与控制端会话保持已停止且不自动连接）。
  void _applyRestoredStatus(SessionEntry e) {
    final safe = _statusFromName(e.lastStatus) == SessionStatus.error
        ? SessionStatus.error
        : SessionStatus.stopped;
    if (e.isAgent) {
      e.agent!.state.status = safe;
    } else {
      e.controller!.state.status = safe;
    }
    e.lastStatus = safe.name;
  }

  // ── 运行期实例 ──────────────────────────────────────────────────────────

  void _attachRuntime(SessionEntry e) {
    if (e.isAgent) {
      if (e.agent != null) return;
      final a = AgentController(
        host: _hostFactory(),
        elevatedHost: _elevatedHostFactory(elevatedDir(e.id)),
        mirror: StateMirror(home, prefix: statePrefix(e.id)),
        agentHome: agentHome(e.id),
        resolveBinary: _resolveAgent,
        extraEnv: extraEnv,
        long: e.long,
      );
      a.state.elevated = selfElevated;
      e.agent = a;
    } else {
      if (e.controller != null) return;
      final c = ControllerController(
        resolveCli: _resolveCli,
        extraEnv: extraEnv,
        home: home,
        connectTimeoutText: e.connectTimeoutText.isEmpty ? '90s' : e.connectTimeoutText,
        long: e.long,
      );
      e.controller = c;
    }
    _applyParams(e);
    void listener() => _onRuntimeChanged(e);
    _listeners[e.id] = listener;
    (e.agent ?? e.controller)!.addListener(listener);
  }

  /// 把清单里的参数落到运行期控制器上。
  void _applyParams(SessionEntry e) {
    if (e.isAgent) {
      final a = e.agent!;
      final s = a.state;
      if (e.relay.isNotEmpty) s.relay = e.relay;
      s.mode = e.mode.isEmpty ? 'shell' : e.mode;
      s.privilege = e.privilege.isEmpty ? 'user' : e.privilege;
      s.name = e.name;
      s.ttlText = e.ttlText.isEmpty ? '2h' : e.ttlText;
      s.idleText = e.idleText.isEmpty ? '15m' : e.idleText;
      s.pairTtlText = e.pairTtlText.isEmpty ? '5m' : e.pairTtlText;
      a.long = e.long;
    } else {
      final c = e.controller!;
      if (e.relay.isNotEmpty) c.state.relay = e.relay;
      c.state.name = e.name;
      c.long = e.long;
      c.connectTimeoutText = e.connectTimeoutText.isEmpty ? '90s' : e.connectTimeoutText;
    }
  }

  void _detachRuntime(SessionEntry e) {
    final l = _listeners.remove(e.id);
    if (l != null) {
      e.agent?.removeListener(l);
      e.controller?.removeListener(l);
    }
    e.agent?.dispose();
    e.controller?.dispose();
    e.agent = null;
    e.controller = null;
  }

  void _onRuntimeChanged(SessionEntry e) {
    if (_disposed) return;
    _sync(e);
  }

  void _sync(SessionEntry e) {
    if (_disposed) return;
    final status = e.status;
    final sid = e.isAgent ? e.agent!.state.sid : e.controller!.state.sid;
    final changed = e.lastStatus != status.name || (sid.isNotEmpty && e.sid != sid);
    e.lastStatus = status.name;
    if (sid.isNotEmpty) e.sid = sid;
    if (changed) unawaited(persist());
    notifyListeners();
  }

  String _freeId(String? wanted) {
    final w = wanted?.trim() ?? '';
    if (w.isNotEmpty && !_sessions.any((e) => e.id == w)) return w;
    for (var i = 0; i < 64; i++) {
      final id = List.generate(8, (_) => _idAlphabet[_random.nextInt(_idAlphabet.length)]).join();
      if (!_sessions.any((e) => e.id == id)) return id;
    }
    return 's${DateTime.now().microsecondsSinceEpoch.toRadixString(36)}';
  }

  static const _idAlphabet = 'abcdefghjkmnpqrstuvwxyz23456789';

  @override
  void dispose() {
    _disposed = true;
    for (final e in List<SessionEntry>.from(_sessions)) {
      _detachRuntime(e);
    }
    _listeners.clear();
    super.dispose();
  }
}
