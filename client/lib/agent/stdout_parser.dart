import 'dart:convert';

import 'models.dart';

class ParseOutcome {
  ParseOutcome({this.events = const [], this.signals = const []});
  final List<LogEvent> events;
  final List<Signal> signals;
}

/// Pure stdout grammar parser (design.md event table). Windows CRLF is
/// stripped by the caller; continuation lines and RESULT blocks keep state
/// in [ParserContext] across calls.
class ParserContext {
  String? pendingRecvClient;
  String? pendingRecvId;
  bool inResult = false;
  String resultHead = '';
  String resultSection = '';
  int resultOut = 0;
  bool stderr = false;
}

class StdoutParser {
  static final _audit = RegExp(
      r'^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})) (START|RECV|EXEC|SEND|REJECTED|BYE|STOP|ERROR)\b(.*)$');
  static final _pairCode = RegExp(r'^  PAIR CODE:  ([0-9A-Z]{4}-[0-9A-Z]{4})$');
  static final _valid = RegExp(r'^  valid (\S+);');
  static final _unreachable = RegExp(r'^\[pair\] relay unreachable: (.*) \(retry in 3s\)$');
  static final _rotating = RegExp(r'^\[pair\] code expired unpaired, rotating$');
  static final _collision = RegExp(r'^\[pair\] code collision, regenerating \((\d)/3\)$');
  static final _paired = RegExp(r'^\[paired\] session (\S+) established$');
  static final _mode = RegExp(r'^mode: (gui|shell)$');
  static final _resultHead =
      RegExp(r'^<<< RESULT id=(\S+) client=(\S+) shell=(\S+) exit=(-?\d+) truncated=(true|false)$');
  static final _prompt = RegExp(r'^\[tether\] client=(\S+) cmd=(.*)$');
  static final _warning = RegExp(r'^warning: (.*)$');
  static final _autoWarn = RegExp(r'^WARNING: policy=auto .*$');
  static final _sep = RegExp(r'^={10,}$');
  static final _recv = RegExp(r'^id=(\S+) client=(\S+) shell=(\S*) cwd=(\S*) timeout=(\d+)s');
  static final _recvInput = RegExp(r'^id=(\S+) client=(\S+) events=(\d+)');
  static final _recvScreen = RegExp(r'^id=(\S+) client=(\S+) monitor=(\d+)(?: level=(\d+))?');
  static final _exec = RegExp(r'^id=(\S+) exit=(-?\d+) dur=(\d+)ms truncated=(true|false) timed_out=(true|false)');
  static final _execInput = RegExp(r'^id=(\S+) injected=(\d+) dur=(\d+)ms(?: failed="((?:[^"\\]|\\.)*)")?');
  static final _execScreen =
      RegExp(r'^id=(\S+) level=(\d+) bytes=(\d+) sha=(\S+) (\d+)x(\d+) monitor=(\d+) dur=(\d+)ms');
  static final _rejected = RegExp(r'^(?:ctrl )?id=(\S+) reason="((?:[^"\\]|\\.)*)"');
  static final _purpose = RegExp(r'purpose="((?:[^"\\]|\\.)*)"');
  static final _thumb = RegExp(r'thumb="((?:[^"\\]|\\.)*)"');
  static final _start = RegExp(r'^policy=(\S+) mode=(\S+) host=(\S+) user=(\S+) ttl=(\S+) agent=(\S+)');
  static final _startClient =
      RegExp(r'^sid=(\S+) name=(\S+) host=(\S+) policy=(\S+) mode=(\S*) os=(\S*) arch=(\S*) shell=(\S*)');
  static final _inputSummary = RegExp(r'^\s+\d+ events: ');
  static final _dur = RegExp(r'(\d+)([hms])');

  /// Undoes Go's %q quoting so Windows paths and quoted text read as written.
  static String _unescape(String s) {
    final out = StringBuffer();
    for (var i = 0; i < s.length; i++) {
      final c = s[i];
      if (c != r'\' || i + 1 >= s.length) {
        out.write(c);
        continue;
      }
      final n = s[++i];
      switch (n) {
        case 'n':
          out.write('\n');
        case 'r':
          out.write('\r');
        case 't':
          out.write('\t');
        case '\\':
          out.write(r'\');
        case '"':
          out.write('"');
        default:
          out.write(n);
      }
    }
    return out.toString();
  }

  static ParseOutcome parseLine(String raw, ParserContext ctx, DateTime now) {
    final line = raw.replaceAll('\r', '');
    final ev = <LogEvent>[];
    final sig = <Signal>[];
    LogEvent e(LogTag t, String m, {int bo = 0, int bi = 0, String? purpose, String? thumbPath}) =>
        LogEvent(now, t, m, bytesOut: bo, bytesIn: bi, purpose: purpose, thumbPath: thumbPath);
    String? quoted(RegExp re, String s) {
      final m = re.firstMatch(s);
      return m == null ? null : _unescape(m.group(1)!);
    }

    if (ctx.inResult) {
      if (line == '  ------------------') {
        ctx.inResult = false;
        ev.add(e(LogTag.result, '${ctx.resultHead} · stdout/stderr ${ctx.resultOut}B → relay', bo: ctx.resultOut));
        ctx.resultOut = 0;
        ctx.resultHead = '';
      } else if (line == '  ----- stdout -----') {
        ctx.resultSection = 'stdout';
      } else if (line == '  ----- stderr -----') {
        ctx.resultSection = 'stderr';
      } else if (line.startsWith('  ') && ctx.resultSection.isNotEmpty) {
        ctx.resultOut += utf8.encode(line.substring(2)).length;
      }
      return ParseOutcome(events: ev, signals: sig);
    }

    if (ctx.pendingRecvId != null) {
      if (line.startsWith('  cmd: ')) {
        final cmd = line.substring(7);
        ev.add(e(LogTag.cmd, 'exec "$cmd" · client=${ctx.pendingRecvClient}', bi: utf8.encode(cmd).length));
        ctx.pendingRecvId = null;
        ctx.pendingRecvClient = null;
        return ParseOutcome(events: ev, signals: sig);
      }
      ev.add(e(LogTag.cmd, 'exec id=${ctx.pendingRecvId} · client=${ctx.pendingRecvClient}'));
      ctx.pendingRecvId = null;
      ctx.pendingRecvClient = null;
      // fall through: current line still needs parsing
    }

    final a = _audit.firstMatch(line);
    if (a != null) {
      final kind = a.group(2)!;
      final rest = a.group(3)!.trimLeft();
      switch (kind) {
        case 'START':
          final m = _start.firstMatch(rest);
          if (m != null) {
            sig.add(StartSignal(
                ttl: parseGoDuration(m.group(5)!),
                agentVersion: m.group(6)!,
                mode: m.group(2)!,
                policy: m.group(1)!));
            ev.add(e(LogTag.caps, 'probe ok · mode=${m.group(2)} · policy=${m.group(1)} · agent ${m.group(6)}'));
          } else {
            final c = _startClient.firstMatch(rest);
            if (c != null) {
              sig.add(ControllerStartSignal(
                  name: c.group(2)!,
                  host: c.group(3)!,
                  policy: c.group(4)!,
                  mode: c.group(5)!,
                  os: c.group(6)!,
                  arch: c.group(7)!,
                  shell: c.group(8)!));
              ev.add(e(LogTag.caps,
                  'session ${c.group(2)} · ${c.group(6)}/${c.group(7)} · policy=${c.group(4)} · mode=${c.group(5)}'));
            }
          }
        case 'RECV':
          if (rest.startsWith('input ')) {
            final m = _recvInput.firstMatch(rest.substring(6));
            if (m != null) {
              final n = int.parse(m.group(3)!);
              ev.add(e(LogTag.input, 'input events=$n · client=${m.group(2)}',
                  bi: n * 64, purpose: quoted(_purpose, rest)));
            }
          } else if (rest.startsWith('screen ')) {
            final m = _recvScreen.firstMatch(rest.substring(7));
            if (m != null) {
              ev.add(e(LogTag.screen, 'capture request · monitor=${m.group(3)} · client=${m.group(2)}'));
            }
          } else if (rest.startsWith('res ')) {
            final m = _exec.firstMatch(rest.substring(4));
            if (m != null) {
              ev.add(e(LogTag.result, 'exit=${m.group(2)} · ${m.group(3)}ms · truncated=${m.group(4)}'));
            }
          } else {
            final m = _recv.firstMatch(rest);
            if (m != null) {
              ctx.pendingRecvId = m.group(1);
              ctx.pendingRecvClient = m.group(2);
            }
          }
        case 'SEND':
          if (rest.startsWith('input ')) {
            final m = _recvInput.firstMatch(rest.substring(6));
            if (m != null) {
              final n = int.parse(m.group(3)!);
              ev.add(e(LogTag.input, 'input events=$n · client=${m.group(2)}',
                  bi: n * 64, purpose: quoted(_purpose, rest)));
            }
          } else if (rest.startsWith('screen ')) {
            final m = _recvScreen.firstMatch(rest.substring(7));
            if (m != null) {
              ev.add(e(LogTag.screen,
                  'capture request · monitor=${m.group(3)} · level=${m.group(4) ?? '0'} · client=${m.group(2)}'));
            }
          } else {
            // The daemon prefixes its command sends with `cmd `; the agent does not.
            final m = _recv.firstMatch(rest.startsWith('cmd ') ? rest.substring(4) : rest);
            if (m != null) {
              ctx.pendingRecvId = m.group(1);
              ctx.pendingRecvClient = m.group(2);
            }
          }
        case 'EXEC':
          if (rest.startsWith('input ')) {
            final m = _execInput.firstMatch(rest.substring(6));
            if (m != null) {
              final failed = m.group(4);
              ev.add(e(LogTag.input,
                  'injected=${m.group(2)} · ${m.group(3)}ms${failed != null ? ' · failed=${_unescape(failed)}' : ''}',
                  purpose: quoted(_purpose, rest)));
            }
          } else if (rest.startsWith('screen ')) {
            final m = _execScreen.firstMatch(rest.substring(7));
            if (m != null) {
              final bytes = int.parse(m.group(3)!);
              ev.add(e(LogTag.screen,
                  'capture level=${m.group(2)} · ${m.group(5)}x${m.group(6)} · ${bytes}B · ${m.group(8)}ms',
                  bo: bytes, thumbPath: quoted(_thumb, rest)));
            }
          } else {
            final m = _exec.firstMatch(rest);
            if (m != null) {
              ev.add(e(LogTag.result, 'exit=${m.group(2)} · ${m.group(3)}ms · truncated=${m.group(4)}'));
            }
          }
        case 'REJECTED':
          final m = _rejected.firstMatch(rest);
          ev.add(e(LogTag.warn,
              'rejected id=${m?.group(1) ?? '?'} · ${m == null ? rest : _unescape(m.group(2)!)}'));
        case 'BYE':
          ev.add(e(LogTag.relay, 'bye $rest'));
          sig.add(ByeSignal());
        case 'STOP':
          ev.add(e(LogTag.relay, 'agent stop'));
        case 'ERROR':
          ev.add(e(LogTag.err, rest));
      }
      return ParseOutcome(events: ev, signals: sig);
    }

    final pc = _pairCode.firstMatch(line);
    if (pc != null) {
      sig.add(PairCodeSignal(pc.group(1)!));
      ev.add(e(LogTag.pair, 'code ${pc.group(1)} generated'));
      return ParseOutcome(events: ev, signals: sig);
    }
    final va = _valid.firstMatch(line);
    if (va != null) {
      sig.add(PairTtlSignal(parseGoDuration(va.group(1)!)));
      return ParseOutcome(events: ev, signals: sig);
    }
    final un = _unreachable.firstMatch(line);
    if (un != null) {
      sig.add(RetrySignal(un.group(1)!));
      ev.add(e(LogTag.relay, 'relay unreachable: ${un.group(1)} (retry in 3s)'));
      return ParseOutcome(events: ev, signals: sig);
    }
    if (_rotating.hasMatch(line)) {
      ev.add(e(LogTag.pair, 'code expired unpaired, rotating'));
      return ParseOutcome(events: ev, signals: sig);
    }
    final co = _collision.firstMatch(line);
    if (co != null) {
      ev.add(e(LogTag.pair, 'code collision, regenerating (${co.group(1)}/3)'));
      return ParseOutcome(events: ev, signals: sig);
    }
    final pa = _paired.firstMatch(line);
    if (pa != null) {
      sig.add(PairedSignal(pa.group(1)!));
      ev.add(e(LogTag.pair, 'paired · session ${pa.group(1)} established'));
      ev.add(e(LogTag.relay, 'websocket established · protocol v3'));
      return ParseOutcome(events: ev, signals: sig);
    }
    final mo = _mode.firstMatch(line);
    if (mo != null) {
      sig.add(ModeSignal(mo.group(1)!));
      return ParseOutcome(events: ev, signals: sig);
    }
    final rh = _resultHead.firstMatch(line);
    if (rh != null) {
      ctx.inResult = true;
      ctx.resultHead = 'result id=${rh.group(1)} exit=${rh.group(4)} truncated=${rh.group(5)}';
      ctx.resultSection = '';
      ctx.resultOut = 0;
      return ParseOutcome(events: ev, signals: sig);
    }
    final pr = _prompt.firstMatch(line);
    if (pr != null) {
      sig.add(ConfirmSignal(pr.group(1)!, pr.group(2)!));
      return ParseOutcome(events: ev, signals: sig);
    }
    final wa = _warning.firstMatch(line);
    if (wa != null) {
      ev.add(e(LogTag.warn, wa.group(1)!));
      return ParseOutcome(events: ev, signals: sig);
    }
    if (_autoWarn.hasMatch(line)) {
      ev.add(e(LogTag.warn, line));
      return ParseOutcome(events: ev, signals: sig);
    }
    if (line.trim().isEmpty ||
        _sep.hasMatch(line) ||
        _inputSummary.hasMatch(line) ||
        line.startsWith('  host:') ||
        line == '  On your local machine:' ||
        line.startsWith('    tether-control connect') ||
        line.startsWith('  Only read-only') ||
        line.startsWith('  Every command') ||
        line.startsWith('  Commands run automatically') ||
        line.startsWith('allow? [y/N]')) {
      return ParseOutcome(events: ev, signals: sig);
    }
    ev.add(e(ctx.stderr ? LogTag.err : LogTag.agent, line));
    return ParseOutcome(events: ev, signals: sig);
  }

  static Duration parseGoDuration(String s) {
    var d = Duration.zero;
    for (final m in _dur.allMatches(s)) {
      final n = int.parse(m.group(1)!);
      switch (m.group(2)) {
        case 'h':
          d += Duration(hours: n);
        case 'm':
          d += Duration(minutes: n);
        case 's':
          d += Duration(seconds: n);
      }
    }
    return d;
  }
}