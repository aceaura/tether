import 'dart:convert';
import 'dart:io';

import 'package:path/path.dart' as p;

import '../agent/models.dart';

const _homeDefine = String.fromEnvironment('TETHER_HOME');

String tetherHome() {
  if (_homeDefine.isNotEmpty) return _homeDefine;
  final env = Platform.environment['TETHER_HOME'];
  if (env != null && env.isNotEmpty) return env;
  final base = Platform.environment['USERPROFILE'] ?? Platform.environment['HOME'] ?? '.';
  return p.join(base, '.tether');
}

/// Smoke observability mirror (R10): atomic ui-state.json + ui-comm.log.
///
/// 多会话下每个被控端会话用自己的 [prefix]（`ui-<会话ID>`）写镜像，同时仍维护
/// 无前缀的 `ui-state.json` / `ui-comm.log` 作为「最近一次会话」的兼容镜像
/// （Requirement 6.2）。[prefix] 就是 `ui` 时兼容镜像与自身是同一个文件，只写一次。
class StateMirror {
  StateMirror(this.home, {this.prefix = 'ui', this.compatPrefix = 'ui', this.compat = true});

  final String home;
  final String prefix;

  /// 兼容镜像的前缀（默认 `ui`，即 `ui-state.json` / `ui-comm.log`）。
  final String compatPrefix;

  /// 是否维护兼容镜像；单会话调用方保持默认即可。
  final bool compat;

  final List<LogEvent> _pending = [];
  DateTime _lastFlush = DateTime.fromMillisecondsSinceEpoch(0);

  bool get _writesCompat => compat && prefix != compatPrefix;

  String get statePath => p.join(home, '$prefix-state.json');
  String get commPath => p.join(home, '$prefix-comm.log');
  String get compatStatePath => p.join(home, '$compatPrefix-state.json');
  String get compatCommPath => p.join(home, '$compatPrefix-comm.log');

  void queueLog(LogEvent e) => _pending.add(e);

  void flushLogs({bool force = false}) {
    final now = DateTime.now();
    if (_pending.isEmpty) return;
    if (!force && now.difference(_lastFlush).inMilliseconds < 500) return;
    _lastFlush = now;
    final batch = List<LogEvent>.from(_pending);
    _pending.clear();
    final buf = StringBuffer();
    for (final e in batch) {
      buf.writeln('${e.ts.toUtc().toIso8601String()} ${e.tag.name} ${e.msg}');
    }
    final text = buf.toString();
    _append(commPath, text);
    if (_writesCompat) _append(compatCommPath, text);
  }

  void _append(String path, String text) {
    try {
      final f = File(path);
      f.parent.createSync(recursive: true);
      f.writeAsStringSync(text, mode: FileMode.append, flush: true);
    } catch (_) {
      // mirror is best-effort; UI must not fail on it
    }
  }

  void writeState(SessionState s, {bool long = false}) {
    final map = {
      'updatedAt': DateTime.now().toUtc().toIso8601String(),
      'status': s.status.name,
      'pairCode': s.pairCode,
      'pairExpiresAt': s.pairExpiresAt?.toUtc().toIso8601String(),
      'sid': s.sid,
      'mode': s.mode,
      'privilege': s.privilege,
      'elevated': s.elevated,
      'relayPreset': s.relayPreset,
      'long': long,
      'ttlSec': s.ttl.inSeconds,
      'idleSec': s.idle.inSeconds,
      'startedAt': s.startedAt?.toUtc().toIso8601String(),
      'lastEventAt': s.lastEventAt?.toUtc().toIso8601String(),
      'outBytes': s.outBytes,
      'inBytes': s.inBytes,
      'agentPid': s.agentPid,
      'agentVersion': s.agentVersion,
    };
    final text = const JsonEncoder.withIndent('  ').convert(map);
    _writeAtomic(statePath, text);
    if (_writesCompat) _writeAtomic(compatStatePath, text);
  }

  void _writeAtomic(String path, String text) {
    try {
      Directory(home).createSync(recursive: true);
      final tmp = File('$path.tmp');
      tmp.writeAsStringSync(text, flush: true);
      tmp.renameSync(path);
    } catch (_) {
      // best-effort
    }
  }
}