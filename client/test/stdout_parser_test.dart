import 'package:flutter_test/flutter_test.dart';
import 'package:tether_desktop_gui/agent/models.dart';
import 'package:tether_desktop_gui/agent/stdout_parser.dart';
import 'package:tether_desktop_gui/agent/text_cap.dart';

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
    final head = p(
      '2026-12-05T10:00:00Z RECV id=abc client=cli shell=bash cwd=/tmp timeout=30s',
    );
    expect(head.events, isEmpty);
    expect(head.signals, isEmpty);
    final cont = p('  cmd: echo hi');
    expect(cont.events.single.tag, LogTag.cmd);
    expect(cont.events.single.msg, contains('echo hi'));
    expect(cont.events.single.bytesIn, 7);
  });

  test('SEND cmd on the controller side pairs with its continuation line', () {
    final head = p(
      '2026-12-05T10:00:00Z SEND cmd id=abc client=cli shell= cwd= timeout=120s',
    );
    expect(head.events, isEmpty);
    final cont = p('  cmd: echo controller-side-ok');
    expect(cont.events.single.tag, LogTag.cmd);
    expect(cont.events.single.msg, contains('echo controller-side-ok'));
  });

  test('RECV without continuation still logs the request', () {
    p(
      '2026-12-05T10:00:00Z RECV id=abc client=cli shell=bash cwd=/tmp timeout=30s',
    );
    final next = p('2026-12-05T10:00:01Z STOP');
    expect(next.events.first.tag, LogTag.cmd);
    expect(next.events.first.msg, contains('id=abc'));
  });

  test('EXEC input keeps the quoted failure reason', () {
    final head = p(
      '2026-12-05T10:00:02Z EXEC input id=abc injected=2 dur=5ms '
      'failed="mouse:move: bad \\"x\\""',
    );
    expect(head.events, isEmpty);
    final out = p('2026-12-05T10:00:03Z STOP');
    final ev = out.events.first;
    expect(ev.tag, LogTag.input);
    expect(ev.msg, contains('injected=2'));
    expect(ev.msg, contains('failed='));
  });

  test('EXEC screen counts bytes toward outBytes', () {
    final out = p(
      '2026-12-05T10:00:03Z EXEC screen id=abc level=1 bytes=1234 sha=deadbeef '
      '1280x720 monitor=0 dur=90ms',
    );
    expect(out.events.single.tag, LogTag.screen);
    expect(out.events.single.bytesOut, 1234);
    expect(out.events.single.msg, contains('1280x720'));
  });

  test('REJECTED keeps escaped quotes in the reason', () {
    final out = p(
      '2026-12-05T10:00:04Z REJECTED ctrl id=abc reason="caps: \\"screen\\" unsupported"',
    );
    expect(out.events.single.tag, LogTag.warn);
    expect(out.events.single.msg, contains('screen'));
    expect(out.events.single.msg, contains('id=abc'));
  });

  test('RESULT block emits one event with the reply body and byte count', () {
    final head = p(
      '<<< RESULT id=abc client=cli shell=bash exit=0 truncated=false',
    );
    expect(head.events, isEmpty);
    p('  ----- stdout -----');
    p('  hello');
    p('  ----- stderr -----');
    p('  err');
    final tail = p('  ------------------');
    expect(tail.events.single.tag, LogTag.result);
    expect(tail.events.single.bytesOut, 8);
    expect(tail.events.single.msg, contains('exit=0'));
    expect(tail.events.single.body, 'stdout:\nhello\nstderr:\nerr');
  });

  test('a result carries the command it answers', () {
    p(
      '2026-12-05T10:00:00Z RECV id=abc client=cli shell=bash cwd=/tmp timeout=30s',
    );
    p('  cmd: echo hi');
    p('<<< RESULT id=abc client=cli shell=bash exit=0 truncated=false');
    p('  ----- stdout -----');
    p('  hi');
    p('  ----- stderr -----');
    p('  (empty)');
    final tail = p('  ------------------');
    expect(tail.events.single.cmdText, 'echo hi');
    expect(tail.events.single.body, 'stdout:\nhi');
  });

  test('the controller-side RECV res block carries the reply body too', () {
    p(
      '2026-12-05T10:00:00Z SEND cmd id=abc client=cli shell=powershell cwd= timeout=120s',
    );
    p('  cmd: Get-Date');
    final head = p(
      '2026-12-05T10:00:01Z RECV res id=abc exit=0 dur=12ms truncated=false timed_out=false',
    );
    expect(head.events, isEmpty);
    p('  ----- stdout -----');
    p('  line one');
    p('  line two');
    p('  ----- stderr -----');
    p('  (empty)');
    final tail = p('  ------------------');
    final ev = tail.events.single;
    expect(ev.tag, LogTag.result);
    expect(ev.cmdText, 'Get-Date');
    expect(ev.body, 'stdout:\nline one\nline two');
  });

  test('a result without any output has no body', () {
    p('<<< RESULT id=abc client=cli shell=bash exit=0 truncated=false');
    p('  ----- stdout -----');
    p('  (empty)');
    p('  ----- stderr -----');
    p('  (empty)');
    final tail = p('  ------------------');
    expect(tail.events.single.body, isNull);
  });

  test('a reply longer than 1K is capped with the omitted character count', () {
    p('<<< RESULT id=abc client=cli shell=bash exit=0 truncated=false');
    p('  ----- stdout -----');
    p('  ${'a' * 1500}');
    p('  ----- stderr -----');
    p('  (empty)');
    final tail = p('  ------------------');
    final body = tail.events.single.body!;
    expect(body, contains('… +${1508 - logTextMaxChars} 字符'));
    expect(body.runes.length, lessThan(1508));
  });

  test('PAIR CODE yields the pair signal and a pair event', () {
    final out = p('  PAIR CODE:  ABCD-1234');
    expect(out.signals.whereType<PairCodeSignal>().single.code, 'ABCD-1234');
    expect(out.events.single.tag, LogTag.pair);
  });

  test('paired yields the session signal plus relay event', () {
    final out = p('[paired] session 9f3a2b established');
    expect(out.signals.whereType<PairedSignal>().single.sid, '9f3a2b');
    expect(
      out.events.map((e) => e.tag),
      containsAll([LogTag.pair, LogTag.relay]),
    );
  });

  test('unreachable yields a retry signal', () {
    final out = p(
      '[pair] relay unreachable: dial tcp: i/o timeout (retry in 3s)',
    );
    expect(out.signals.whereType<RetrySignal>(), hasLength(1));
    expect(out.events.single.tag, LogTag.relay);
  });

  test('unreachable keeps the retry duration the agent actually printed', () {
    final out = p(
      '[pair] relay unreachable: dial tcp: i/o timeout (retry in 1m30s)',
    );
    expect(out.signals.whereType<RetrySignal>(), hasLength(1));
    expect(out.events.single.msg, contains('retry in 1m30s'));
  });

  test('quota reply yields a cooldown signal with the wait it announced', () {
    final out = p(
      '[pair] relay quota/auth window: wss: relay error rate_limited: quota '
      '(waiting 10m0s, not exiting)',
    );
    final sig = out.signals.whereType<CooldownSignal>().single;
    expect(sig.reason, contains('rate_limited'));
    expect(sig.wait, const Duration(minutes: 10));
    expect(out.events.single.tag, LogTag.warn);
  });

  test('long re-pair lines yield retry signals and keep their reason', () {
    final failed = p(
      '[long] pairing failed: dial tcp: refused (re-pairing in 4s)',
    );
    expect(failed.signals.whereType<RetrySignal>(), hasLength(1));
    expect(failed.events.single.tag, LogTag.relay);

    final ended = p(
      '[long] session ended (reason=session_closed): closed — re-pairing in 8s',
    );
    expect(ended.signals.whereType<RetrySignal>(), hasLength(1));
    expect(ended.events.single.msg, contains('reason=session_closed'));
  });

  test('temporary relay repair lines yield retry signals', () {
    final ended = p(
      '[session] session ended (reason=session_closed): re-pair required — re-pairing in 2s',
    );
    expect(ended.signals.whereType<RetrySignal>(), hasLength(1));
    final failed = p(
      '[session] pairing failed: relay unavailable (re-pairing in 4s)',
    );
    expect(failed.signals.whereType<RetrySignal>(), hasLength(1));
  });

  test('other long notices surface as warn', () {
    final out = p('[long] relay 未回显 long：已降级为重新配对');
    expect(out.signals, isEmpty);
    expect(out.events.single.tag, LogTag.warn);
  });

  test('warning lines map to warn', () {
    expect(p('warning: audit file unavailable').events.single.tag, LogTag.warn);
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
    expect(
      out.signals.whereType<PairTtlSignal>().single.ttl,
      const Duration(minutes: 12),
    );
  });

  test('EXEC input carries the purpose sentence', () {
    final head = p(
      '2026-12-05T10:00:02Z EXEC input id=abc injected=2 dur=5ms '
      'purpose="open the terminal and focus the prompt"',
    );
    expect(head.events, isEmpty);
    final out = p('2026-12-05T10:00:03Z STOP');
    expect(out.events.first.tag, LogTag.input);
    expect(out.events.first.purpose, 'open the terminal and focus the prompt');
  });

  test('SEND input logs the purpose on the controller side', () {
    final head = p(
      '2026-12-05T10:00:02Z SEND input id=abc client=cli events=3 '
      'purpose="click the retry button"',
    );
    expect(head.events, isEmpty);
    final out = p('2026-12-05T10:00:03Z STOP');
    expect(out.events.first.tag, LogTag.input);
    expect(out.events.first.purpose, 'click the retry button');
  });

  test('input summary line becomes the readable key/mouse detail', () {
    final head = p(
      '2026-12-05T10:00:02Z EXEC input id=abc injected=4 dur=5ms purpose="点开设置"',
    );
    expect(head.events, isEmpty);
    final out = p(
      '  4 events: key ctrl down; key c down; key c up; key ctrl up',
    );
    final ev = out.events.single;
    expect(ev.tag, LogTag.input);
    expect(ev.msg, contains('injected=4'));
    expect(ev.purpose, '点开设置');
    expect(ev.inputDetail, '按键 ctrl+c');
  });

  test('RECV input picks up mouse coordinates from its summary line', () {
    p('2026-12-05T10:00:02Z RECV input id=abc client=cli events=3');
    final out = p('  3 events: move 640,400; mouse left down; mouse left up');
    expect(out.events.single.inputDetail, '鼠标移动到 (640,400)；鼠标左键点击（640,400）');
  });

  test('input without a summary line still logs the request', () {
    p('2026-12-05T10:00:02Z RECV input id=abc client=cli events=2');
    final next = p('2026-12-05T10:00:03Z STOP');
    expect(next.events.first.tag, LogTag.input);
    expect(next.events.first.inputDetail, isNull);
  });

  test('an orphan event summary line stays out of the log', () {
    expect(p('  3 events: move 10,20').events, isEmpty);
  });

  test('EXEC screen carries the unescaped thumbnail path', () {
    final out = p(
      '2026-12-05T10:00:03Z EXEC screen id=abc level=1 bytes=1234 sha=deadbeef '
      '1280x720 monitor=0 dur=90ms thumb="C:\\\\Users\\\\ace\\\\.tether\\\\screens\\\\abc.jpg"',
    );
    expect(
      out.events.single.thumbPath,
      r'C:\Users\ace\.tether\screens\abc.jpg',
    );
  });

  test('RECV res maps to a result event', () {
    final head = p(
      '2026-12-05T10:00:04Z RECV res id=abc exit=0 dur=12ms truncated=false timed_out=false',
    );
    expect(head.events, isEmpty);
    final next = p('2026-12-05T10:00:05Z STOP');
    expect(next.events.first.tag, LogTag.result);
    expect(next.events.first.msg, contains('exit=0'));
  });

  test('client START yields the controller start signal', () {
    final out = p(
      '2026-12-05T10:00:00Z START sid=9f3a name=box host=box '
      'mode=gui os=windows arch=amd64 shell=powershell',
    );
    final sig = out.signals.whereType<ControllerStartSignal>().single;
    expect(sig.name, 'box');
    expect(sig.host, 'box');
    expect(sig.mode, 'gui');
    expect(sig.shell, 'powershell');
    expect(out.events.single.tag, LogTag.caps);
  });

  test('an older client START line with a policy field still parses', () {
    final out = p(
      '2026-12-05T10:00:00Z START sid=9f3a name=box host=box policy=confirm '
      'mode=gui os=windows arch=amd64 shell=powershell',
    );
    final sig = out.signals.whereType<ControllerStartSignal>().single;
    expect(sig.name, 'box');
    expect(sig.mode, 'gui');
    expect(sig.shell, 'powershell');
  });

  test('START parses ttl, mode and agent version', () {
    final out = p(
      '2026-12-05T10:00:00Z START mode=gui host=pc user=ace '
      'ttl=2h0m0s agent=v0.2.1',
    );
    final sig = out.signals.whereType<StartSignal>().single;
    expect(sig.ttl, const Duration(hours: 2));
    expect(sig.mode, 'gui');
    expect(sig.agentVersion, 'v0.2.1');
    expect(out.events.single.tag, LogTag.caps);
    expect(out.events.single.msg, isNot(contains('policy')));
  });

  test('an older agent START line with a policy field still parses', () {
    final out = p(
      '2026-12-05T10:00:00Z START policy=confirm mode=gui host=pc user=ace '
      'ttl=2h0m0s agent=v0.2.1',
    );
    final sig = out.signals.whereType<StartSignal>().single;
    expect(sig.ttl, const Duration(hours: 2));
    expect(sig.mode, 'gui');
    expect(sig.agentVersion, 'v0.2.1');
    expect(out.events.single.tag, LogTag.caps);
  });

  test('BYE yields the bye signal', () {
    final out = p('2026-12-05T10:00:09Z BYE reason=holder stopped');
    expect(out.signals.whereType<ByeSignal>(), hasLength(1));
  });

  test('parseGoDuration handles h/m/s', () {
    expect(
      StdoutParser.parseGoDuration('1h30m0s'),
      const Duration(minutes: 90),
    );
    expect(StdoutParser.parseGoDuration('15m'), const Duration(minutes: 15));
  });
}
