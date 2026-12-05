import 'package:flutter_test/flutter_test.dart';
import 'package:tether_desktop_gui/agent/models.dart';
import 'package:tether_desktop_gui/agent/stdout_parser.dart';

void main() {
  late ParserContext ctx;
  late DateTime now;

  setUp(() {
    ctx = ParserContext();
    now = DateTime.utc(2026, 12, 5, 10);
  });

  ParseOutcome p(String line) => StdoutParser.parseLine(line, ctx, now);

  test('strips CRLF and maps audit STOP', () {
    final out = p('2026-12-05T10:00:00Z STOP\r');
    expect(out.events.single.tag, LogTag.relay);
    expect(out.events.single.msg, 'agent stop');
    expect(out.events.single.msg.contains('\r'), isFalse);
  });

  test('RECV buffers until the cmd continuation line', () {
    final head = p('2026-12-05T10:00:00Z RECV id=abc client=cli shell=bash cwd=/tmp timeout=30s');
    expect(head.events, isEmpty);
    expect(head.signals, isEmpty);
    final cont = p('  cmd: echo hi');
    expect(cont.events.single.tag, LogTag.cmd);
    expect(cont.events.single.msg, contains('echo hi'));
    expect(cont.events.single.bytesIn, 7);
  });

  test('SEND cmd on the controller side pairs with its continuation line', () {
    final head = p('2026-12-05T10:00:00Z SEND cmd id=abc client=cli shell= cwd= timeout=120s');
    expect(head.events, isEmpty);
    final cont = p('  cmd: echo controller-side-ok');
    expect(cont.events.single.tag, LogTag.cmd);
    expect(cont.events.single.msg, contains('echo controller-side-ok'));
  });

  test('RECV without continuation still logs the request', () {
    p('2026-12-05T10:00:00Z RECV id=abc client=cli shell=bash cwd=/tmp timeout=30s');
    final next = p('2026-12-05T10:00:01Z STOP');
    expect(next.events.first.tag, LogTag.cmd);
    expect(next.events.first.msg, contains('id=abc'));
  });

  test('EXEC input keeps the quoted failure reason', () {
    final out = p('2026-12-05T10:00:02Z EXEC input id=abc injected=2 dur=5ms '
        'failed="mouse:move: bad \\"x\\""');
    expect(out.events.single.tag, LogTag.input);
    expect(out.events.single.msg, contains('injected=2'));
    expect(out.events.single.msg, contains('failed='));
  });

  test('EXEC screen counts bytes toward outBytes', () {
    final out = p('2026-12-05T10:00:03Z EXEC screen id=abc level=1 bytes=1234 sha=deadbeef '
        '1280x720 monitor=0 dur=90ms');
    expect(out.events.single.tag, LogTag.screen);
    expect(out.events.single.bytesOut, 1234);
    expect(out.events.single.msg, contains('1280x720'));
  });

  test('REJECTED keeps escaped quotes in the reason', () {
    final out = p('2026-12-05T10:00:04Z REJECTED ctrl id=abc reason="policy=readonly: \\"screen\\" denied"');
    expect(out.events.single.tag, LogTag.warn);
    expect(out.events.single.msg, contains('screen'));
    expect(out.events.single.msg, contains('id=abc'));
  });

  test('RESULT block emits one event and counts stdout/stderr bytes', () {
    final head = p('<<< RESULT id=abc client=cli shell=bash exit=0 truncated=false');
    expect(head.events, isEmpty);
    p('  ----- stdout -----');
    p('  hello');
    p('  ----- stderr -----');
    p('  err');
    final tail = p('  ------------------');
    expect(tail.events.single.tag, LogTag.result);
    expect(tail.events.single.bytesOut, 8);
    expect(tail.events.single.msg, contains('exit=0'));
  });

  test('PAIR CODE yields the pair signal and a pair event', () {
    final out = p('  PAIR CODE:  ABCD-1234');
    expect(out.signals.whereType<PairCodeSignal>().single.code, 'ABCD-1234');
    expect(out.events.single.tag, LogTag.pair);
  });

  test('paired yields the session signal plus relay event', () {
    final out = p('[paired] session 9f3a2b established');
    expect(out.signals.whereType<PairedSignal>().single.sid, '9f3a2b');
    expect(out.events.map((e) => e.tag), containsAll([LogTag.pair, LogTag.relay]));
  });

  test('unreachable yields a retry signal', () {
    final out = p('[pair] relay unreachable: dial tcp: i/o timeout (retry in 3s)');
    expect(out.signals.whereType<RetrySignal>(), hasLength(1));
    expect(out.events.single.tag, LogTag.relay);
  });

  test('confirm prompt yields a signal and the allow line is ignored', () {
    final out = p('[tether] client=cli cmd=echo hi');
    final sig = out.signals.whereType<ConfirmSignal>().single;
    expect(sig.client, 'cli');
    expect(sig.cmd, 'echo hi');
    expect(p('allow? [y/N] ').events, isEmpty);
  });

  test('warning lines map to warn', () {
    expect(p('warning: audit file unavailable').events.single.tag, LogTag.warn);
    expect(p('WARNING: policy=auto runs every command').events.single.tag, LogTag.warn);
  });

  test('unknown lines map to agent, stderr to err', () {
    expect(p('some unexpected line').events.single.tag, LogTag.agent);
    ctx.stderr = true;
    expect(p('boom').events.single.tag, LogTag.err);
  });

  test('banner noise is ignored', () {
    for (final line in [
      '==============',
      '',
      '  host: workstation',
      '  On your local machine:',
      '    tether-control connect ABCD-1234',
    ]) {
      expect(p(line).events, isEmpty, reason: line);
    }
  });

  test('valid line yields the pair TTL signal and no event', () {
    final out = p('  valid 12m0s; a fresh code prints if it expires');
    expect(out.events, isEmpty);
    expect(out.signals.whereType<PairTtlSignal>().single.ttl, const Duration(minutes: 12));
  });

  test('EXEC input carries the purpose sentence', () {
    final out = p('2026-12-05T10:00:02Z EXEC input id=abc injected=2 dur=5ms '
        'purpose="open the terminal and focus the prompt"');
    expect(out.events.single.tag, LogTag.input);
    expect(out.events.single.purpose, 'open the terminal and focus the prompt');
  });

  test('SEND input logs the purpose on the controller side', () {
    final out = p('2026-12-05T10:00:02Z SEND input id=abc client=cli events=3 '
        'purpose="click the retry button"');
    expect(out.events.single.tag, LogTag.input);
    expect(out.events.single.purpose, 'click the retry button');
  });

  test('raw input event continuation stays out of the log', () {
    expect(p('  3 events: mouse:move:10,20 key:ctrl+c').events, isEmpty);
  });

  test('EXEC screen carries the unescaped thumbnail path', () {
    final out = p('2026-12-05T10:00:03Z EXEC screen id=abc level=1 bytes=1234 sha=deadbeef '
        '1280x720 monitor=0 dur=90ms thumb="C:\\\\Users\\\\ace\\\\.tether\\\\screens\\\\abc.jpg"');
    expect(out.events.single.thumbPath, r'C:\Users\ace\.tether\screens\abc.jpg');
  });

  test('RECV res maps to a result event', () {
    final out = p('2026-12-05T10:00:04Z RECV res id=abc exit=0 dur=12ms truncated=false timed_out=false');
    expect(out.events.single.tag, LogTag.result);
    expect(out.events.single.msg, contains('exit=0'));
  });

  test('client START yields the controller start signal', () {
    final out = p('2026-12-05T10:00:00Z START sid=9f3a name=box host=box policy=confirm '
        'mode=gui os=windows arch=amd64 shell=powershell');
    final sig = out.signals.whereType<ControllerStartSignal>().single;
    expect(sig.name, 'box');
    expect(sig.host, 'box');
    expect(sig.mode, 'gui');
    expect(sig.shell, 'powershell');
    expect(out.events.single.tag, LogTag.caps);
  });

  test('START parses ttl, mode, policy and agent version', () {
    final out = p('2026-12-05T10:00:00Z START policy=confirm mode=gui host=pc user=ace '
        'ttl=2h0m0s agent=v0.2.1');
    final sig = out.signals.whereType<StartSignal>().single;
    expect(sig.ttl, const Duration(hours: 2));
    expect(sig.mode, 'gui');
    expect(sig.policy, 'confirm');
    expect(sig.agentVersion, 'v0.2.1');
    expect(out.events.single.tag, LogTag.caps);
  });

  test('BYE yields the bye signal', () {
    final out = p('2026-12-05T10:00:09Z BYE reason=holder stopped');
    expect(out.signals.whereType<ByeSignal>(), hasLength(1));
  });

  test('parseGoDuration handles h/m/s', () {
    expect(StdoutParser.parseGoDuration('1h30m0s'), const Duration(minutes: 90));
    expect(StdoutParser.parseGoDuration('15m'), const Duration(minutes: 15));
  });
}
