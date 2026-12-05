import 'dart:convert';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:integration_test/integration_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:tether_desktop_gui/main.dart';
import 'package:tether_desktop_gui/state/agent_controller.dart';
import 'package:tether_desktop_gui/state/state_mirror.dart';

const relayToken =
    String.fromEnvironment('TETHER_RELAY', defaultValue: 'tether1:ap-east-1:x6gt57fq2e');
const agentBinDefine = String.fromEnvironment('TETHER_AGENT_BIN');
const proxy = 'http://127.0.0.1:7897';

Map<String, String> cliEnv(String home) => {
      ...Platform.environment,
      'TETHER_HOME': home,
      'TETHER_RELAY_URL': relayToken,
      if (!(Platform.environment['HTTPS_PROXY']?.isNotEmpty ?? false)) 'HTTPS_PROXY': proxy,
      'PATH': '${Directory.current.path}${Platform.pathSeparator}.smoke${Platform.pathSeparator}bin'
          '${Platform.isWindows ? ';' : ':'}${Platform.environment['PATH'] ?? ''}',
    };

Future<ProcessResult> cliRun(String bin, List<String> args, String home) =>
    Process.run(bin, args, environment: cliEnv(home), workingDirectory: Directory.current.path)
        .timeout(const Duration(seconds: 120));

Map<String, dynamic> readState(String agentHome) {
  final f = File('$agentHome/ui-state.json');
  if (!f.existsSync()) return {};
  try {
    return jsonDecode(f.readAsStringSync()) as Map<String, dynamic>;
  } catch (_) {
    return {};
  }
}

String logTail(String agentHome, [int n = 25]) {
  final f = File('$agentHome/ui-comm.log');
  if (!f.existsSync()) return '(no ui-comm.log)';
  final lines = f.readAsLinesSync();
  return lines.skip(lines.length > n ? lines.length - n : 0).join('\n');
}

String diagnose(String tail) {
  if (tail.contains('bad_version') || tail.contains('404')) {
    return 'DIAGNOSIS: relay rejected the handshake (bad_version/404) — the token '
        '$relayToken is stale or the relay was redeployed.';
  }
  if (tail.contains('auth window elapsed') || tail.contains('rate_limited')) {
    return 'DIAGNOSIS: relay per-IP rate limit (20 hello/connect + 10 pair attempts per '
        '10 minutes). The agent and the CLI share one egress IP through $proxy, and the '
        'agent re-hellos every 3s while it retries — wait 10 minutes and rerun.';
  }
  if (tail.contains('unreachable')) {
    return 'DIAGNOSIS: relay unreachable — check HTTPS_PROXY ($proxy) and network.';
  }
  return 'DIAGNOSIS: see agent log above.';
}

Future<void> pumpUntil(WidgetTester tester, bool Function() cond,
    {required String what, required String agentHome, Duration timeout = const Duration(seconds: 90)}) async {
  final end = DateTime.now().add(timeout);
  while (DateTime.now().isBefore(end)) {
    await tester.pump(const Duration(milliseconds: 200));
    if (cond()) return;
    await Future<void>.delayed(const Duration(milliseconds: 200));
  }
  final tail = logTail(agentHome);
  fail('timeout waiting for $what\n$tail\n${diagnose(tail)}');
}

Future<String> waitPairCode(WidgetTester tester, String agentHome) async {
  String code = '';
  await pumpUntil(tester, () {
    code = (readState(agentHome)['pairCode'] as String?) ?? '';
    return code.isNotEmpty;
  }, what: 'pair code', agentHome: agentHome);
  return code;
}

/// The relay tears a finished session's pairing slot down asynchronously, so a
/// client that pairs right after the previous session's stop can hit
/// `pair_not_found: pair slot gone`; the agent then rotates its code while the
/// daemon keeps retrying the dead one. Retry with whatever code the agent is
/// currently advertising — a rotated one when it rotated, the same one when it
/// did not (rate limiting and RPC timeouts leave the code in place).
Future<void> connectSession(WidgetTester tester,
    {required String cli, required String agentHome, required String cliHome}) async {
  final attempts = <String>[];
  for (var attempt = 1; attempt <= 3; attempt++) {
    // A CLI RPC timeout can hide a pairing the daemon already completed.
    if (readState(agentHome)['status'] == 'paired') return;
    final code = await waitPairCode(tester, agentHome);
    final res = await cliRun(cli, ['connect', code], cliHome);
    if (res.exitCode == 0) return;
    attempts.add('attempt $attempt code=$code exit=${res.exitCode} '
        'out=${res.stdout} err=${res.stderr}');
    if (readState(agentHome)['status'] != 'paired') {
      await cliRun(cli, ['daemon-stop'], cliHome);
    }
    await Future<void>.delayed(const Duration(seconds: 3));
  }
  final tail = logTail(agentHome);
  fail('connect failed after 3 attempts:\n${attempts.join('\n')}\n$tail\n${diagnose(tail)}');
}

Future<void> waitStatus(WidgetTester tester, String agentHome, String status) => pumpUntil(
      tester,
      () => readState(agentHome)['status'] == status,
      what: 'status=$status',
      agentHome: agentHome,
    );

Future<void> waitLog(WidgetTester tester, String agentHome, List<String> needles) => pumpUntil(
      tester,
      () {
        final f = File('$agentHome/ui-comm.log');
        if (!f.existsSync()) return false;
        final text = f.readAsStringSync();
        return needles.every(text.contains);
      },
      what: 'log containing ${needles.join(" + ")}',
      agentHome: agentHome,
    );

Future<void> stopSession(WidgetTester tester, String agentHome) async {
  await tester.tap(find.byKey(const Key('stop-button')));
  await tester.pump();
  await waitStatus(tester, agentHome, 'stopped');
}

/// The relay tears a finished session's pairing slot down asynchronously, so an
/// agent that registers inside that window loses its slot mid-handshake.
Future<void> settle() => Future<void>.delayed(const Duration(seconds: 15));

void main() {
  IntegrationTestWidgetsFlutterBinding.ensureInitialized();

  late Directory root;
  late String agentHome;
  late AgentController c;
  late String cli;
  late String agentBin;

  setUp(() {
    root = Directory.systemTemp.createTempSync('tether-l1');
    agentHome = '${root.path}/tether-l1-home';
    final smokeBin =
        '${Directory.current.path}${Platform.pathSeparator}.smoke${Platform.pathSeparator}bin';
    cli = '$smokeBin${Platform.pathSeparator}tether-control.exe';
    agentBin = agentBinDefine.isNotEmpty
        ? agentBinDefine
        : '${Directory.current.path}${Platform.pathSeparator}assets${Platform.pathSeparator}bin'
            '${Platform.pathSeparator}windows${Platform.pathSeparator}tether-agent.exe';
    c = AgentController(
      mirror: StateMirror(agentHome),
      resolveBinary: () => File(agentBin).existsSync() ? agentBin : null,
      extraEnv: {
        if (!(Platform.environment['HTTPS_PROXY']?.isNotEmpty ?? false)) 'HTTPS_PROXY': proxy,
      },
    );
    c.state.relay = relayToken;
    c.state.policy = 'confirm';
    c.state.mode = 'shell';
  });

  tearDown(() async {
    c.dispose();
    await Future<void>.delayed(const Duration(milliseconds: 500));
    try {
      root.deleteSync(recursive: true);
    } on FileSystemException {
      // Windows may still hold daemon files; harmless for the smoke.
    }
  });

  testWidgets('live AWS relay smoke: confirm, gui screen/input, shell reject', (tester) async {
    await tester.binding.setSurfaceSize(const Size(1200, 800));
    await tester.pumpWidget(TetherApp(controller: c));
    await tester.pump();
    expect(find.byKey(const Key('start-button')), findsOneWidget);

    // ---- phase 1: policy=confirm, exec needs an in-window confirmation ----
    await tester.tap(find.byKey(const Key('start-button')));
    await tester.pump();
    final cliHome1 = '${root.path}/cli1';
    await connectSession(tester, cli: cli, agentHome: agentHome, cliHome: cliHome1);
    await waitStatus(tester, agentHome, 'paired');

    final execF = cliRun(cli, ['exec', '--', 'echo ui-smoke-ok'], cliHome1);
    await pumpUntil(tester, () => find.byKey(const Key('confirm-bar')).evaluate().isNotEmpty,
        what: 'confirm bar', agentHome: agentHome);
    await tester.tap(find.byKey(const Key('allow-button')));
    await tester.pump();
    final exec = await execF.timeout(const Duration(seconds: 90));
    expect(exec.exitCode, 0, reason: 'exec failed: ${exec.stdout}${exec.stderr}');
    expect(exec.stdout, contains('ui-smoke-ok'));
    await waitLog(tester, agentHome, ['result id=', 'exit=0']);

    // deny path: the agent rejects the command and audits REJECTED
    final denyF = cliRun(cli, ['exec', '--', 'echo ui-smoke-deny'], cliHome1);
    await pumpUntil(tester, () => find.byKey(const Key('confirm-bar')).evaluate().isNotEmpty,
        what: 'confirm bar for deny', agentHome: agentHome);
    await tester.tap(find.byKey(const Key('deny-button')));
    await tester.pump();
    final deniedExec = await denyF.timeout(const Duration(seconds: 90));
    expect(deniedExec.exitCode, isNot(0),
        reason: 'denied exec must fail: ${deniedExec.stdout}${deniedExec.stderr}');
    await waitLog(tester, agentHome, ['rejected']);

    await stopSession(tester, agentHome);
    await cliRun(cli, ['daemon-stop'], cliHome1);
    await settle();

    // ---- phase 2: mode=gui, policy=auto, screen + input ----
    await tester.tap(find.byKey(const Key('config-button')));
    await tester.pump();
    await tester.tap(find.byKey(const Key('policy-auto')));
    await tester.pump();
    await tester.tap(find.byKey(const Key('mode-gui')));
    await tester.pump();
    await tester.tap(find.byKey(const Key('start-button')));
    await tester.pump();

    final cliHome2 = '${root.path}/cli2';
    await connectSession(tester, cli: cli, agentHome: agentHome, cliHome: cliHome2);
    await waitStatus(tester, agentHome, 'paired');

    final png = '${root.path}/s.png';
    final scr = await cliRun(cli, ['screen', '--level', '1', '-o', png], cliHome2);
    expect(scr.exitCode, 0, reason: 'screen failed: ${scr.stdout}${scr.stderr}');
    expect(File(png).existsSync(), isTrue, reason: 'screen produced no png');
    await waitLog(tester, agentHome, ['capture level=1']);

    final inp = await cliRun(cli, ['input', '--', 'mouse:move:640,400'], cliHome2);
    expect(inp.exitCode, 0, reason: 'input failed: ${inp.stdout}${inp.stderr}');
    await waitLog(tester, agentHome, ['injected=']);

    await stopSession(tester, agentHome);
    await cliRun(cli, ['daemon-stop'], cliHome2);
    await settle();

    // ---- phase 3: mode=shell, screen must be refused ----
    await tester.tap(find.byKey(const Key('config-button')));
    await tester.pump();
    await tester.tap(find.byKey(const Key('mode-shell')));
    await tester.pump();
    await tester.tap(find.byKey(const Key('start-button')));
    await tester.pump();

    final cliHome3 = '${root.path}/cli3';
    await connectSession(tester, cli: cli, agentHome: agentHome, cliHome: cliHome3);
    await waitStatus(tester, agentHome, 'paired');

    // In shell mode the agent's caps declare screen unsupported, so the CLI
    // short-circuits with ExitRejected and never reaches the agent.
    final noPng = '${root.path}/no.png';
    final denied = await cliRun(cli, ['screen', '--level', '1', '-o', noPng], cliHome3);
    expect(denied.exitCode, isNot(0), reason: 'screen must fail in shell mode: ${denied.stdout}');
    expect(denied.stderr, contains('unsupported on remote'),
        reason: 'expected a caps refusal, got: ${denied.stdout}${denied.stderr}');
    expect(File(noPng).existsSync(), isFalse, reason: 'shell mode must not produce a png');

    await stopSession(tester, agentHome);
    await cliRun(cli, ['daemon-stop'], cliHome3);
  });
}
