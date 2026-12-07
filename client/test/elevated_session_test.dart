import 'dart:async';
import 'dart:io';

import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:tether_desktop_gui/agent/models.dart';
import 'package:tether_desktop_gui/agent/process_host.dart';
import 'package:tether_desktop_gui/state/agent_controller.dart';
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
  void kill() => killed = true;

  void emit(String line) => _lines.add(HostLine(line, false));

  void exitWith(int code) => _exits.add(code);
}

void main() {
  late Directory home;
  late FakeHost pipeHost;
  late FakeHost elevatedHost;
  late AgentController c;

  setUp(() {
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(SystemChannels.platform, (call) async => null);
    home = Directory.systemTemp.createTempSync('tether-privilege-test');
    pipeHost = FakeHost();
    elevatedHost = FakeHost();
    c = AgentController(
      host: pipeHost,
      elevatedHost: elevatedHost,
      mirror: StateMirror(home.path),
      resolveBinary: () => 'fake/tether-agent',
    );
    c.state.relay = 'ws://127.0.0.1:8091';
    c.state.name = 'box';
  });

  tearDown(() {
    c.dispose();
    home.deleteSync(recursive: true);
  });

  test('admin privilege spawns the one session on the elevated host', () async {
    c.state.privilege = 'admin';
    await c.start();

    expect(pipeHost.args, isEmpty);
    expect(elevatedHost.args, containsAllInOrder(['-relay', 'ws://127.0.0.1:8091']));
    expect(elevatedHost.args, containsAllInOrder(['-name', 'box']));
    expect(elevatedHost.args, isNot(contains('-policy')));
    expect(elevatedHost.args, isNot(contains('-confirm-stdio')));
    expect(elevatedHost.args.join(' '), isNot(contains('-admin')));
    expect(c.state.elevated, isTrue);
  });

  test('current user privilege spawns on the piped host', () async {
    expect(c.state.privilege, 'user');
    await c.start();

    expect(pipeHost.args, isNotEmpty);
    expect(pipeHost.args, containsAllInOrder(['-relay', 'ws://127.0.0.1:8091', '-mode', 'shell']));
    expect(pipeHost.args, isNot(contains('-policy')));
    expect(pipeHost.args, isNot(contains('-confirm-stdio')));
    expect(elevatedHost.args, isEmpty);
    expect(c.state.elevated, isFalse);
  });

  test('an already elevated process needs no second prompt', () async {
    c.state.elevated = true;
    c.state.privilege = 'admin';
    await c.start();

    expect(pipeHost.args, isNotEmpty);
    expect(elevatedHost.args, isEmpty);
    expect(c.state.elevated, isTrue);
  });

  test('without an elevated host the admin choice falls back to the pipe', () async {
    final plain = AgentController(
      host: FakeHost(),
      mirror: StateMirror(home.path),
      resolveBinary: () => 'fake/tether-agent',
    );
    addTearDown(plain.dispose);
    plain.state.relay = 'ws://127.0.0.1:8091';
    plain.state.privilege = 'admin';
    await plain.start();

    expect(plain.state.status, SessionStatus.starting);
  });

  test('a rejected relay never spawns on either host', () async {
    c.state.relay = 'http://nope';
    c.state.privilege = 'admin';
    await c.start();

    expect(c.configError, isNotNull);
    expect(pipeHost.args, isEmpty);
    expect(elevatedHost.args, isEmpty);
    expect(c.state.status, SessionStatus.config);
  });

  test('stop kills the host that actually runs the session', () async {
    c.state.privilege = 'admin';
    await c.start();

    c.stop();
    expect(elevatedHost.killed, isTrue);
    expect(pipeHost.killed, isFalse);

    elevatedHost.exitWith(0);
    await Future<void>.delayed(Duration.zero);
    expect(c.state.status, SessionStatus.stopped);
  });

  test('only ui-state.json is mirrored, and it carries the privilege', () async {
    c.state.privilege = 'admin';
    await c.start();
    elevatedHost.emit('  PAIR CODE:  ABCD-1234');
    await Future<void>.delayed(Duration.zero);

    final state = File('${home.path}/ui-state.json').readAsStringSync();
    expect(state, contains('ABCD-1234'));
    expect(state, contains('"privilege": "admin"'));
    expect(state, isNot(contains('"policy"')));
    expect(state, isNot(contains('confirmPending')));
    expect(File('${home.path}/ui-elevated-state.json').existsSync(), isFalse);
    expect(File('${home.path}/ui-elevated-comm.log').existsSync(), isFalse);
  });

  testWidgets('config view offers the two privilege choices', (tester) async {
    await tester.binding.setSurfaceSize(const Size(1100, 720));
    await tester.pumpWidget(MaterialApp(
      theme: buildTheme(),
      home: Scaffold(body: ConfigView(controller: c)),
    ));
    await tester.pump();

    expect(find.byKey(const Key('privilege-user')), findsOneWidget);
    expect(find.byKey(const Key('privilege-admin')), findsOneWidget);
    expect(find.text('当前用户'), findsOneWidget);
    expect(find.text('管理员'), findsOneWidget);
    expect(find.text('以当前用户权限运行'), findsOneWidget);
    expect(find.text('以管理员权限运行，需系统授权'), findsOneWidget);
    expect(find.byKey(const Key('elevated-toggle')), findsNothing);
    expect(find.byKey(const Key('policy-auto')), findsNothing);
    expect(find.textContaining('全部放行'), findsNothing);
    expect(c.state.privilege, 'user');

    await tester.tap(find.byKey(const Key('privilege-admin')));
    await tester.pump();
    expect(c.state.privilege, 'admin');

    await tester.tap(find.byKey(const Key('privilege-user')));
    await tester.pump();
    expect(c.state.privilege, 'user');
  });

  testWidgets('the two privilege cards match the mode cards', (tester) async {
    await tester.binding.setSurfaceSize(const Size(1100, 720));
    await tester.pumpWidget(MaterialApp(
      theme: buildTheme(),
      home: Scaffold(body: ConfigView(controller: c)),
    ));
    await tester.pump();

    Size sizeOf(Key k) => tester.getSize(find.byKey(k));
    expect(sizeOf(const Key('privilege-user')).width, sizeOf(const Key('mode-shell')).width);
    expect(sizeOf(const Key('privilege-admin')).width, sizeOf(const Key('mode-gui')).width);
    expect(sizeOf(const Key('privilege-user')).height, sizeOf(const Key('mode-shell')).height);
  });

  testWidgets('run view has no session tabs', (tester) async {
    await tester.binding.setSurfaceSize(const Size(1100, 720));
    c.state.privilege = 'admin';
    await c.start();

    await tester.pumpWidget(MaterialApp(
      theme: buildTheme(),
      home: Scaffold(body: RunView(controller: c)),
    ));
    await tester.pump();

    expect(find.byKey(const Key('tab-normal')), findsNothing);
    expect(find.byKey(const Key('tab-elevated')), findsNothing);
    expect(find.byKey(const Key('confirm-bar')), findsNothing);
    // V1 右栏键值两列：键「权限」与值「管理员/root」分列渲染。
    expect(find.text('权限'), findsWidgets);
    expect(find.text('管理员/root'), findsOneWidget);
  });
}
