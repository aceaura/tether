import 'dart:async';
import 'dart:io';

import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:tether_desktop_gui/agent/models.dart';
import 'package:tether_desktop_gui/agent/process_host.dart';
import 'package:tether_desktop_gui/state/agent_controller.dart';
import 'package:tether_desktop_gui/state/agent_sessions.dart';
import 'package:tether_desktop_gui/state/state_mirror.dart';
import 'package:tether_desktop_gui/theme.dart';
import 'package:tether_desktop_gui/ui/config_view.dart';
import 'package:tether_desktop_gui/ui/run_view.dart';

class FakeHost extends ProcessHost {
  final _lines = StreamController<HostLine>.broadcast();
  final _exits = StreamController<int>.broadcast();
  List<String> args = [];
  bool killed = false;

  @override
  Stream<HostLine> get lines => _lines.stream;

  @override
  Stream<int> get exits => _exits.stream;

  @override
  int get pid => 4242;

  @override
  Future<void> spawn(String binary, List<String> args, Map<String, String> env) async {
    this.args = args;
  }

  @override
  void writeKey(String key) {}

  @override
  void kill() => killed = true;

  void emit(String line) => _lines.add(HostLine(line, false));

  void exitWith(int code) => _exits.add(code);
}

void main() {
  late Directory home;
  late FakeHost normalHost;
  late FakeHost elevatedHost;
  late AgentController normal;
  late AgentController elevated;
  late AgentSessions sessions;

  setUp(() {
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(SystemChannels.platform, (call) async => null);
    home = Directory.systemTemp.createTempSync('tether-elevated-test');
    normalHost = FakeHost();
    elevatedHost = FakeHost();
    normal = AgentController(
      host: normalHost,
      mirror: StateMirror(home.path),
      resolveBinary: () => 'fake/tether-agent',
    );
    elevated = AgentController(
      host: elevatedHost,
      mirror: StateMirror(home.path, prefix: 'ui-elevated'),
      resolveBinary: () => 'fake/tether-agent',
      elevated: true,
    );
    sessions = AgentSessions(normal: normal, elevated: elevated);
    normal.state.relay = 'ws://127.0.0.1:8091';
    normal.state.policy = 'confirm';
    normal.state.name = 'box';
  });

  tearDown(() {
    sessions.dispose();
    normal.dispose();
    elevated.dispose();
    home.deleteSync(recursive: true);
  });

  test('the elevated session copies the config, forces auto and takes the -admin label', () async {
    sessions.setElevatedWanted(true);
    await sessions.start();

    expect(normalHost.args, contains('-confirm-stdio'));
    expect(elevatedHost.args, containsAllInOrder(['-policy', 'auto']));
    expect(elevatedHost.args, containsAllInOrder(['-name', 'box-admin']));
    expect(elevatedHost.args, isNot(contains('-confirm-stdio')));
    expect(elevatedHost.args, containsAllInOrder(['-relay', 'ws://127.0.0.1:8091']));
    expect(elevated.state.elevated, isTrue);
    expect(elevated.state.mode, normal.state.mode);
    expect(elevated.state.pairTtlText, normal.state.pairTtlText);
  });

  test('without the switch only the normal session starts', () async {
    await sessions.start();

    expect(normalHost.args, isNotEmpty);
    expect(elevatedHost.args, isEmpty);
    expect(sessions.elevatedActive, isFalse);
    expect(sessions.onElevatedTab, isFalse);
    expect(sessions.current, same(normal));
  });

  test('a rejected relay keeps the elevated session from starting', () async {
    normal.state.relay = 'http://nope';
    sessions.setElevatedWanted(true);
    await sessions.start();

    expect(normal.configError, isNotNull);
    expect(elevatedHost.args, isEmpty);
    expect(sessions.showRun, isFalse);
  });

  test('the elevated tab only exists once the session is wanted', () {
    sessions.selectTab(1);
    expect(sessions.onElevatedTab, isFalse);

    sessions.setElevatedWanted(true);
    sessions.selectTab(1);
    expect(sessions.onElevatedTab, isTrue);
    expect(sessions.current, same(elevated));

    sessions.selectTab(0);
    expect(sessions.current, same(normal));
  });

  test('stop stops both sessions and config is only reachable once nothing is live', () async {
    sessions.setElevatedWanted(true);
    await sessions.start();

    sessions.stop();
    expect(normalHost.killed, isTrue);
    expect(elevatedHost.killed, isTrue);

    sessions.backToConfig();
    expect(sessions.showRun, isTrue);

    normalHost.exitWith(0);
    elevatedHost.exitWith(0);
    await Future<void>.delayed(Duration.zero);
    expect(normal.state.status, SessionStatus.stopped);
    expect(elevated.state.status, SessionStatus.stopped);

    sessions.backToConfig();
    expect(sessions.showRun, isFalse);
  });

  test('the prefixed mirror keeps the two sessions apart', () async {
    sessions.setElevatedWanted(true);
    await sessions.start();
    normalHost.emit('  PAIR CODE:  ABCD-1234');
    await Future<void>.delayed(Duration.zero);

    expect(File('${home.path}/ui-state.json').readAsStringSync(), contains('ABCD-1234'));
    final elevatedState = File('${home.path}/ui-elevated-state.json').readAsStringSync();
    expect(elevatedState, contains('"elevated": true'));
    expect(elevatedState, isNot(contains('ABCD-1234')));
  });

  testWidgets('config view shows the privilege and the elevated switch', (tester) async {
    await tester.binding.setSurfaceSize(const Size(1100, 720));
    await tester.pumpWidget(MaterialApp(
      theme: buildTheme(),
      home: Scaffold(body: ConfigView(sessions: sessions)),
    ));
    await tester.pump();

    expect(find.byKey(const Key('privilege-label')), findsOneWidget);
    expect(find.text('普通用户'), findsOneWidget);
    expect(find.byKey(const Key('elevated-toggle')), findsOneWidget);
    expect(find.textContaining('固定 auto 策略'), findsNothing);

    await tester.tap(find.byKey(const Key('elevated-toggle')));
    await tester.pump();
    expect(sessions.elevatedWanted, isTrue);
    expect(find.textContaining('固定 auto 策略'), findsOneWidget);
    expect(find.textContaining('stdin 管道'), findsOneWidget);
  });

  testWidgets('an already elevated process gets no switch', (tester) async {
    await tester.binding.setSurfaceSize(const Size(1100, 720));
    normal.state.elevated = true;
    await tester.pumpWidget(MaterialApp(
      theme: buildTheme(),
      home: Scaffold(body: ConfigView(sessions: sessions)),
    ));
    await tester.pump();

    expect(find.text('管理员 / root'), findsOneWidget);
    expect(find.byKey(const Key('elevated-toggle')), findsNothing);
  });

  testWidgets('run view switches between the normal and the elevated session', (tester) async {
    await tester.binding.setSurfaceSize(const Size(1100, 720));
    sessions.setElevatedWanted(true);
    await sessions.start();

    await tester.pumpWidget(MaterialApp(
      theme: buildTheme(),
      home: Scaffold(body: RunView(sessions: sessions)),
    ));
    await tester.pump();

    expect(find.byKey(const Key('tab-normal')), findsOneWidget);
    expect(find.byKey(const Key('tab-elevated')), findsOneWidget);
    expect(find.text('权限 普通用户'), findsOneWidget);

    await tester.tap(find.byKey(const Key('tab-elevated')));
    await tester.pump();
    expect(sessions.onElevatedTab, isTrue);
    expect(find.text('权限 管理员/root'), findsOneWidget);
  });
}
