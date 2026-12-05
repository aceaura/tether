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
/// The elevated session uses its own [prefix] so the two never clobber.
class StateMirror {
  StateMirror(this.home, {this.prefix = 'ui'});
  final String home;
  final String prefix;
  final List<LogEvent> _pending = [];
  DateTime _lastFlush = DateTime.fromMillisecondsSinceEpoch(0);

  void queueLog(LogEvent e) => _pending.add(e);

  void flushLogs({bool force = false}) {
    final now = DateTime.now();
    if (_pending.isEmpty) return;
    if (!force && now.difference(_lastFlush).inMilliseconds < 500) return;
    _lastFlush = now;
    final batch = List<LogEvent>.from(_pending);
    _pending.clear();
    try {
      final f = File(p.join(home, '$prefix-comm.log'));
      f.parent.createSync(recursive: true);
      final buf = StringBuffer();
      for (final e in batch) {
        buf.writeln('${e.ts.toUtc().toIso8601String()} ${e.tag.name} ${e.msg}');
      }
      f.writeAsStringSync(buf.toString(), mode: FileMode.append, flush: true);
    } catch (_) {
      // mirror is best-effort; UI must not fail on it
    }
  }

  void writeState(SessionState s, ConfirmRequest? confirm) {
    try {
      final dir = Directory(home);
      dir.createSync(recursive: true);
      final map = {
        'updatedAt': DateTime.now().toUtc().toIso8601String(),
        'status': s.status.name,
        'pairCode': s.pairCode,
        'pairExpiresAt': s.pairExpiresAt?.toUtc().toIso8601String(),
        'sid': s.sid,
        'mode': s.mode,
        'policy': s.policy,
        'elevated': s.elevated,
        'relayPreset': s.relayPreset,
        'ttlSec': s.ttl.inSeconds,
        'idleSec': s.idle.inSeconds,
        'startedAt': s.startedAt?.toUtc().toIso8601String(),
        'lastEventAt': s.lastEventAt?.toUtc().toIso8601String(),
        'outBytes': s.outBytes,
        'inBytes': s.inBytes,
        'agentPid': s.agentPid,
        'agentVersion': s.agentVersion,
        'confirmPending': confirm != null,
      };
      final tmp = File(p.join(home, '$prefix-state.json.tmp'));
      tmp.writeAsStringSync(const JsonEncoder.withIndent('  ').convert(map), flush: true);
      tmp.renameSync(p.join(home, '$prefix-state.json'));
    } catch (_) {
      // best-effort
    }
  }
}