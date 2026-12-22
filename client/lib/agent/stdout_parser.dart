import 'dart:convert';

import 'input_detail.dart';
import 'models.dart';
import 'text_cap.dart';

class ParseOutcome {
  ParseOutcome({this.events = const [], this.signals = const []});
  final List<LogEvent> events;
  final List<Signal> signals;
}

/// 键鼠审计行要等它的 `N events: …` 汇总行才能带上明细，所以先挂起。
class PendingInput {
  PendingInput(this.msg, {this.bytesIn = 0, this.purpose});
  final String msg;
  final int bytesIn;
  final String? purpose;
}

/// Pure stdout grammar parser (design.md event table). Windows CRLF is
/// stripped by the caller; continuation lines and RESULT blocks keep state
/// in [ParserContext] across calls.
class ParserContext {
  String? pendingRecvClient;
  String? pendingRecvId;
  PendingInput? pendingInput;
  bool inResult = false;
  String resultHead = '';
  String resultId = '';
  String resultSection = '';
  int resultOut = 0;
  final List<String> resultStdout = [];
  final List<String> resultStderr = [];

  /// daemon 的 `RECV res` 行本身没有正文，正文跟在后面的块里。
  String? pendingResHead;
  String? pendingResId;

  /// 命令 id → 命令首行，用来把 result 挂回它回答的那条 cmd。
  final Map<String, String> cmdById = {};
  bool stderr = false;

  void rememberCmd(String id, String cmd) {
    cmdById[id] = cmd;
    while (cmdById.length > 200) {
      cmdById.remove(cmdById.keys.first);
    }
  }
}

class StdoutParser {
  static final _audit = RegExp(
    r'^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})) (START|RECV|EXEC|SEND|REJECTED|BYE|STOP|ERROR)\b(.*)$',
  );
  static final _pairCode = RegExp(r'^  PAIR CODE:  ([0-9A-Z]{4}-[0-9A-Z]{4})$');
  static final _valid = RegExp(r'^  valid (\S+);');
  static final _unreachable = RegExp(
    r'^\[pair\] relay unreachable: (.*) \(retry in (\S+)\)$',
  );
  static final _quota = RegExp(
    r'^\[pair\] relay quota/auth window: (.*) \(waiting (\S+), not exiting\)$',
  );
  static final _rePairFailed = RegExp(
    r'^\[(?:long|session)\] pairing failed: (.*) \(re-pairing in (\S+)\)$',
  );
  static final _rePairEnded = RegExp(
    r'^\[(?:long|session)\] session ended \(reason=(\S+)\): (.*) — re-pairing in (\S+)$',
  );
  static final _longNotice = RegExp(r'^\[long\] (.*)$');
  static final _rotating = RegExp(
    r'^\[pair\] code expired unpaired, rotating$',
  );
  static final _collision = RegExp(
    r'^\[pair\] code collision, regenerating \((\d)/3\)$',
  );
  static final _paired = RegExp(r'^\[paired\] session (\S+) established$');
  static final _mode = RegExp(r'^mode: (gui|shell)$');
  static final _resultHead = RegExp(
    r'^<<< RESULT id=(\S+) client=(\S+) shell=(\S+) exit=(-?\d+) truncated=(true|false)$',
  );
  static final _warning = RegExp(r'^warning: (.*)$');
  static final _sep = RegExp(r'^={10,}$');
  static final _recv = RegExp(
    r'^id=(\S+) client=(\S+) shell=(\S*) cwd=(\S*) timeout=(\d+)s',
  );
  static final _recvInput = RegExp(r'^id=(\S+) client=(\S+) events=(\d+)');
  static final _recvScreen = RegExp(
    r'^id=(\S+) client=(\S+) monitor=(\d+)(?: level=(\d+))?',
  );
  static final _exec = RegExp(
    r'^id=(\S+) exit=(-?\d+) dur=(\d+)ms truncated=(true|false) timed_out=(true|false)',
  );
  static final _execInput = RegExp(
    r'^id=(\S+) injected=(\d+) dur=(\d+)ms(?: failed="((?:[^"\\]|\\.)*)")?',
  );
  static final _execScreen = RegExp(
    r'^id=(\S+) level=(\d+) bytes=(\d+) sha=(\S+) (\d+)x(\d+) monitor=(\d+) dur=(\d+)ms',
  );
  static final _rejected = RegExp(
    r'^(?:ctrl )?id=(\S+) reason="((?:[^"\\]|\\.)*)"',
  );
  static final _purpose = RegExp(r'purpose="((?:[^"\\]|\\.)*)"');
  static final _thumb = RegExp(r'thumb="((?:[^"\\]|\\.)*)"');
  // Older agents prefix the START fields with `policy=…`; the field is gone
  // now, so it is tolerated as an optional non-capturing prefix. `long=…` is
  // likewise optional: long-lived agents print it between ttl and agent.
  static final _start = RegExp(
    r'^(?:policy=\S+ )?mode=(\S+) host=(\S+) user=(\S+) ttl=(\S+) (?:long=\S+ )?agent=(\S+)',
  );
  static final _startClient = RegExp(
    r'^sid=(\S+) name=(\S+) host=(\S+) (?:policy=\S+ )?mode=(\S*) os=(\S*) arch=(\S*) shell=(\S*)',
  );
  static final _inputSummary = RegExp(r'^\s+\d+ events: (.*)$');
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
    LogEvent e(
      LogTag t,
      String m, {
      int bo = 0,
      int bi = 0,
      String? purpose,
      String? thumbPath,
    }) => LogEvent(
      now,
      t,
      m,
      bytesOut: bo,
      bytesIn: bi,
      purpose: purpose,
      thumbPath: thumbPath,
    );
    String? quoted(RegExp re, String s) {
      final m = re.firstMatch(s);
      return m == null ? null : _unescape(m.group(1)!);
    }

    if (ctx.pendingInput != null) {
      final pending = ctx.pendingInput!;
      ctx.pendingInput = null;
      final summary = _inputSummary.firstMatch(line);
      ev.add(
        LogEvent(
          now,
          LogTag.input,
          pending.msg,
          bytesIn: pending.bytesIn,
          purpose: pending.purpose,
          inputDetail: summary == null
              ? null
              : renderInputDetail(summary.group(1)!),
        ),
      );
      if (summary != null) return ParseOutcome(events: ev, signals: sig);
    }

    if (ctx.inResult) {
      if (line == '  ------------------') {
        ctx.inResult = false;
        ev.add(
          LogEvent(
            now,
            LogTag.result,
            '${ctx.resultHead} · ${ctx.resultOut}B',
            bytesOut: ctx.resultOut,
            cmdText: ctx.cmdById[ctx.resultId],
            body: _body(ctx),
          ),
        );
        ctx.resultOut = 0;
        ctx.resultHead = '';
        ctx.resultId = '';
        ctx.resultSection = '';
      } else if (line == '  ----- stdout -----') {
        ctx.resultSection = 'stdout';
      } else if (line == '  ----- stderr -----') {
        ctx.resultSection = 'stderr';
      } else if (line.startsWith('  full output: ')) {
        // 完整输出落在远端文件里，不属于回复正文。
      } else if (line.startsWith('  ') && ctx.resultSection.isNotEmpty) {
        final text = line.substring(2);
        ctx.resultOut += utf8.encode(text).length;
        (ctx.resultSection == 'stdout' ? ctx.resultStdout : ctx.resultStderr)
            .add(text);
      }
      return ParseOutcome(events: ev, signals: sig);
    }

    if (ctx.pendingRecvId != null) {
      if (line.startsWith('  cmd: ')) {
        final id = ctx.pendingRecvId!;
        final cmd = line.substring(7);
        ctx.rememberCmd(id, cmd);
        ev.add(
          e(
            LogTag.cmd,
            'exec id=$id · client=${ctx.pendingRecvClient} · "$cmd"',
            bi: utf8.encode(cmd).length,
          ),
        );
        ctx.pendingRecvId = null;
        ctx.pendingRecvClient = null;
        return ParseOutcome(events: ev, signals: sig);
      }
      ev.add(
        e(
          LogTag.cmd,
          'exec id=${ctx.pendingRecvId} · client=${ctx.pendingRecvClient}',
        ),
      );
      ctx.pendingRecvId = null;
      ctx.pendingRecvClient = null;
      // fall through: current line still needs parsing
    }

    if (ctx.pendingResHead != null) {
      if (line == '  ----- stdout -----') {
        ctx.inResult = true;
        ctx.resultId = ctx.pendingResId!;
        ctx.resultHead = ctx.pendingResHead!;
        ctx.resultSection = 'stdout';
        ctx.resultOut = 0;
        ctx.resultStdout.clear();
        ctx.resultStderr.clear();
        ctx.pendingResHead = null;
        ctx.pendingResId = null;
        return ParseOutcome(events: ev, signals: sig);
      }
      ev.add(
        LogEvent(
          now,
          LogTag.result,
          ctx.pendingResHead!,
          cmdText: ctx.cmdById[ctx.pendingResId!],
        ),
      );
      ctx.pendingResHead = null;
      ctx.pendingResId = null;
      // fall through: the line after a body-less result still needs parsing
    }

    final a = _audit.firstMatch(line);
    if (a != null) {
      final kind = a.group(2)!;
      final rest = a.group(3)!.trimLeft();
      switch (kind) {
        case 'START':
          final m = _start.firstMatch(rest);
          if (m != null) {
            sig.add(
              StartSignal(
                ttl: parseGoDuration(m.group(4)!),
                agentVersion: m.group(5)!,
                mode: m.group(1)!,
              ),
            );
            ev.add(
              e(
                LogTag.caps,
                'probe ok · mode=${m.group(1)} · host=${m.group(2)} · agent ${m.group(5)}',
              ),
            );
          } else {
            final c = _startClient.firstMatch(rest);
            if (c != null) {
              sig.add(
                ControllerStartSignal(
                  name: c.group(2)!,
                  host: c.group(3)!,
                  mode: c.group(4)!,
                  os: c.group(5)!,
                  arch: c.group(6)!,
                  shell: c.group(7)!,
                ),
              );
              ev.add(
                e(
                  LogTag.caps,
                  'session ${c.group(2)} · ${c.group(5)}/${c.group(6)} · mode=${c.group(4)}',
                ),
              );
            }
          }
        case 'RECV':
          if (rest.startsWith('input ')) {
            final m = _recvInput.firstMatch(rest.substring(6));
            if (m != null) {
              final n = int.parse(m.group(3)!);
              ctx.pendingInput = PendingInput(
                'input events=$n · client=${m.group(2)}',
                bytesIn: n * 64,
                purpose: quoted(_purpose, rest),
              );
            }
          } else if (rest.startsWith('screen ')) {
            final m = _recvScreen.firstMatch(rest.substring(7));
            if (m != null) {
              ev.add(
                e(
                  LogTag.screen,
                  'capture request · monitor=${m.group(3)} · client=${m.group(2)}',
                ),
              );
            }
          } else if (rest.startsWith('res ')) {
            final m = _exec.firstMatch(rest.substring(4));
            if (m != null) {
              ctx.pendingResId = m.group(1);
              ctx.pendingResHead =
                  'result id=${m.group(1)} · exit=${m.group(2)} · ${m.group(3)}ms'
                  ' · truncated=${m.group(4)}'
                  '${m.group(5) == 'true' ? ' · timed_out=true' : ''}';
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
              ctx.pendingInput = PendingInput(
                'input events=$n · client=${m.group(2)}',
                bytesIn: n * 64,
                purpose: quoted(_purpose, rest),
              );
            }
          } else if (rest.startsWith('screen ')) {
            final m = _recvScreen.firstMatch(rest.substring(7));
            if (m != null) {
              ev.add(
                e(
                  LogTag.screen,
                  'capture request · monitor=${m.group(3)} · level=${m.group(4) ?? '0'} · client=${m.group(2)}',
                ),
              );
            }
          } else {
            // The daemon prefixes its command sends with `cmd `; the agent does not.
            final m = _recv.firstMatch(
              rest.startsWith('cmd ') ? rest.substring(4) : rest,
            );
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
              ctx.pendingInput = PendingInput(
                'injected=${m.group(2)} · ${m.group(3)}ms${failed != null ? ' · failed=${_unescape(failed)}' : ''}',
                purpose: quoted(_purpose, rest),
              );
            }
          } else if (rest.startsWith('screen ')) {
            final m = _execScreen.firstMatch(rest.substring(7));
            if (m != null) {
              final bytes = int.parse(m.group(3)!);
              ev.add(
                e(
                  LogTag.screen,
                  'capture level=${m.group(2)} · ${m.group(5)}x${m.group(6)} · ${bytes}B · ${m.group(8)}ms',
                  bo: bytes,
                  thumbPath: quoted(_thumb, rest),
                ),
              );
            }
          } else {
            final m = _exec.firstMatch(rest);
            if (m != null) {
              ev.add(
                LogEvent(
                  now,
                  LogTag.result,
                  'result id=${m.group(1)} · exit=${m.group(2)} · ${m.group(3)}ms · truncated=${m.group(4)}',
                  cmdText: ctx.cmdById[m.group(1)!],
                ),
              );
            }
          }
        case 'REJECTED':
          final m = _rejected.firstMatch(rest);
          ev.add(
            e(
              LogTag.warn,
              'rejected id=${m?.group(1) ?? '?'} · ${m == null ? rest : _unescape(m.group(2)!)}',
            ),
          );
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
      ev.add(
        e(
          LogTag.relay,
          'relay unreachable: ${un.group(1)} (retry in ${un.group(2)})',
        ),
      );
      return ParseOutcome(events: ev, signals: sig);
    }
    final q = _quota.firstMatch(line);
    if (q != null) {
      // 限流 / 认证窗口：agent 会等满配额窗口再试，这条会话显示冷却提示
      // （Requirement 1.8）。
      final wait = parseGoDuration(q.group(2)!);
      sig.add(CooldownSignal(q.group(1)!, wait));
      ev.add(
        e(LogTag.warn, 'relay 限流/认证窗口：${q.group(1)}（冷却 ${q.group(2)}，不退出）'),
      );
      return ParseOutcome(events: ev, signals: sig);
    }
    final lf = _rePairFailed.firstMatch(line);
    if (lf != null) {
      sig.add(RetrySignal(lf.group(1)!));
      ev.add(
        e(
          LogTag.relay,
          'pairing failed: ${lf.group(1)} (re-pairing in ${lf.group(2)})',
        ),
      );
      return ParseOutcome(events: ev, signals: sig);
    }
    final le = _rePairEnded.firstMatch(line);
    if (le != null) {
      sig.add(RetrySignal(le.group(2)!));
      ev.add(
        e(
          LogTag.relay,
          'session ended (reason=${le.group(1)}): ${le.group(2)} — re-pairing in ${le.group(3)}',
        ),
      );
      return ParseOutcome(events: ev, signals: sig);
    }
    final ln = _longNotice.firstMatch(line);
    if (ln != null) {
      ev.add(e(LogTag.warn, ln.group(1)!));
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
      ctx.resultId = rh.group(1)!;
      ctx.resultHead =
          'result id=${rh.group(1)} · exit=${rh.group(4)} · truncated=${rh.group(5)}';
      ctx.resultSection = '';
      ctx.resultOut = 0;
      ctx.resultStdout.clear();
      ctx.resultStderr.clear();
      return ParseOutcome(events: ev, signals: sig);
    }
    final wa = _warning.firstMatch(line);
    if (wa != null) {
      ev.add(e(LogTag.warn, wa.group(1)!));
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

  /// stdout/stderr 正文：空段（`(empty)` 占位）不出现，超过上限的部分标成「+N 字符」。
  static String? _body(ParserContext ctx) {
    final parts = <String>[];
    final out = _section(ctx.resultStdout);
    final err = _section(ctx.resultStderr);
    if (out != null) parts.add('stdout:\n$out');
    if (err != null) parts.add('stderr:\n$err');
    if (parts.isEmpty) return null;
    return capLogText(parts.join('\n'));
  }

  static String? _section(List<String> lines) {
    if (lines.isEmpty || (lines.length == 1 && lines.first == '(empty)')) {
      return null;
    }
    return lines.join('\n');
  }
}
