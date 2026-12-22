import 'dart:async';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:tether_desktop_gui/agent/models.dart';
import 'package:tether_desktop_gui/agent/process_host.dart';
import 'package:tether_desktop_gui/main.dart';
import 'package:tether_desktop_gui/state/controller_controller.dart';
import 'package:tether_desktop_gui/state/session_manager.dart';
import 'package:tether_desktop_gui/theme.dart';
import 'package:tether_desktop_gui/ui/controller_config_view.dart';
import 'package:tether_desktop_gui/ui/controller_run_view.dart';
import 'package:tether_desktop_gui/ui/session_create_view.dart';

class _FakeHost extends ProcessHost {
  final _lines = StreamController<HostLine>.broadcast();
  final _exits = StreamController<int>.broadcast();

  @override
  Stream<HostLine> get lines => _lines.stream;

  @override
  Stream<int> get exits => _exits.stream;

  @override
  Future<void> spawn(String binary, List<String> args, Map<String, String> env) async {}

  @override
  void kill() {}
}

SessionManager _manager(Directory home) => SessionManager(
      home: home.path,
      resolveAgentBinary: () => 'fake/tether-agent',
      resolveCliBinary: () => 'fake/tether-control',
      hostFactory: _FakeHost.new,
      elevatedHostFactory: (_) => _FakeHost(),
    );

/// 较矮窗口下表单区自带滚动，点之前先滚进视口，否则 tap 的落点会被滚动视口裁掉。
Future<void> _tap(WidgetTester tester, String key) async {
  final finder = find.byKey(Key(key));
  await tester.ensureVisible(finder);
  await tester.pump();
  await tester.tap(finder);
  await tester.pump();
}

Future<void> _type(WidgetTester tester, String key, String text) async {
  final finder = find.byKey(Key(key));
  await tester.ensureVisible(finder);
  await tester.pump();
  await tester.enterText(finder, text);
  await tester.pump();
}

void _dispose(SessionManager manager, Directory home) {
  manager.dispose();
  try {
    home.deleteSync(recursive: true);
  } on FileSystemException {
    // 在途 persist() 还占着临时目录；测试已经跑完，忽略即可。
  }
}

void main() {
  testWidgets('create page picks a role and only then shows that form', (tester) async {
    await tester.binding.setSurfaceSize(const Size(1180, 720));
    final home = Directory.systemTemp.createTempSync('tether-create-test');
    final manager = _manager(home);
    addTearDown(() => _dispose(manager, home));

    await tester.pumpWidget(MaterialApp(
      theme: buildTheme(),
      home: Scaffold(body: SessionCreateView(manager: manager, onCreated: (_) {})),
    ));
    await tester.pump();

    expect(find.byKey(const Key('role-choice')), findsOneWidget);
    expect(find.byKey(const Key('role-agent')), findsOneWidget);
    expect(find.byKey(const Key('role-controller')), findsOneWidget);
    // 默认不预选：两张卡都在，两个表单都不在。
    expect(find.byKey(const Key('role-hint')), findsOneWidget);
    expect(find.byKey(const Key('agent-form')), findsNothing);
    expect(find.byKey(const Key('controller-form')), findsNothing);
    final body = tester.getRect(find.byType(SessionCreateView));
    final agent = tester.getRect(find.byKey(const Key('role-agent')));
    final controller = tester.getRect(find.byKey(const Key('role-controller')));
    expect(agent.center.dy, controller.center.dy);
    expect((agent.center.dy + controller.center.dy) / 2, closeTo(body.center.dy, 24));

    await _tap(tester, 'role-controller');
    expect(find.byKey(const Key('role-choice')), findsNothing);
    expect(find.byKey(const Key('role-agent')), findsNothing);
    expect(find.byKey(const Key('role-controller')), findsNothing);
    expect(find.byKey(const Key('controller-code-input')), findsOneWidget);
    expect(find.byKey(const Key('controller-start')), findsOneWidget);
    expect(find.byKey(const Key('agent-form')), findsNothing);

    // 「← 重新选择身份」回到未选中态。
    await _tap(tester, 'role-back');
    expect(find.byKey(const Key('role-choice')), findsOneWidget);
    expect(find.byKey(const Key('role-hint')), findsOneWidget);
  });

  testWidgets('default window fits both collapsed create forms without vertical scrolling',
      (tester) async {
    await tester.binding.setSurfaceSize(kDesktopMinSize);
    final home = Directory.systemTemp.createTempSync('tether-create-test');
    final manager = _manager(home);
    addTearDown(() => _dispose(manager, home));

    await tester.pumpWidget(TetherApp(sessions: manager));
    await tester.pump();

    double maxScrollExtent(Key formKey) {
      final scrollable = find
          .descendant(of: find.byKey(formKey), matching: find.byType(Scrollable))
          .first;
      return tester.state<ScrollableState>(scrollable).position.maxScrollExtent;
    }

    await _tap(tester, 'role-agent');
    expect(maxScrollExtent(const Key('agent-form')), 0);

    await _tap(tester, 'role-back');
    await _tap(tester, 'role-controller');
    expect(maxScrollExtent(const Key('controller-form')), 0);
  });

  testWidgets('agent form keeps the session mode in the main area and swaps advanced options',
      (tester) async {
    await tester.binding.setSurfaceSize(const Size(1180, 720));
    final home = Directory.systemTemp.createTempSync('tether-create-test');
    final manager = _manager(home);
    addTearDown(() => _dispose(manager, home));

    await tester.pumpWidget(MaterialApp(
      theme: buildTheme(),
      home: Scaffold(body: SessionCreateView(manager: manager, onCreated: (_) {})),
    ));
    await tester.pump();
    await _tap(tester, 'role-agent');

    // 会话模式在表单主区（不进高级选项），默认临时。
    expect(find.byKey(const Key('session-mode-temporary')), findsOneWidget);
    expect(find.byKey(const Key('session-mode-long')), findsOneWidget);
    // 高级选项两种模式都默认折叠。
    expect(find.byKey(const Key('pair-ttl-input')), findsNothing);

    await _tap(tester, 'advanced-toggle');
    expect(find.byKey(const Key('ttl-input')), findsOneWidget);
    expect(find.byKey(const Key('idle-input')), findsOneWidget);
    expect(find.byKey(const Key('pair-ttl-input')), findsOneWidget);
    expect(find.byKey(const Key('long-mode-note')), findsNothing);

    // 切到长期：保持展开，内容即时替换，TTL / 空闲输入框不出现。
    await _tap(tester, 'session-mode-long');
    expect(find.byKey(const Key('ttl-input')), findsNothing);
    expect(find.byKey(const Key('idle-input')), findsNothing);
    expect(find.byKey(const Key('pair-ttl-input')), findsOneWidget);
    expect(find.byKey(const Key('long-mode-note')), findsOneWidget);

    // 折叠状态在模式切换后仍然保持折叠。
    await _tap(tester, 'advanced-toggle');
    expect(find.byKey(const Key('pair-ttl-input')), findsNothing);
    await _tap(tester, 'session-mode-temporary');
    expect(find.byKey(const Key('pair-ttl-input')), findsNothing);
  });

  testWidgets('controller advanced options contain only connection settings', (tester) async {
    await tester.binding.setSurfaceSize(const Size(1180, 720));
    final home = Directory.systemTemp.createTempSync('tether-create-test');
    final manager = _manager(home);
    addTearDown(() => _dispose(manager, home));

    await tester.pumpWidget(MaterialApp(
      theme: buildTheme(),
      home: Scaffold(body: SessionCreateView(manager: manager, onCreated: (_) {})),
    ));
    await tester.pump();
    await _tap(tester, 'role-controller');

    expect(find.byKey(const Key('controller-session-mode-temporary')), findsNothing);
    expect(find.byKey(const Key('controller-session-mode-long')), findsNothing);
    expect(find.byKey(const Key('controller-mode-authority-note')), findsOneWidget);
    expect(find.byKey(const Key('controller-connect-timeout-input')), findsNothing);

    await _tap(tester, 'controller-advanced-toggle');
    expect(find.byKey(const Key('controller-connect-timeout-input')), findsOneWidget);
    expect(find.byKey(const Key('controller-long-mode-note')), findsNothing);
  });

  testWidgets('invalid input only raises the corner toast and creates nothing', (tester) async {
    await tester.binding.setSurfaceSize(const Size(1180, 720));
    final home = Directory.systemTemp.createTempSync('tether-create-test');
    final manager = _manager(home);
    addTearDown(() => _dispose(manager, home));
    SessionEntry? created;

    await tester.pumpWidget(MaterialApp(
      theme: buildTheme(),
      home: Scaffold(
          body: SessionCreateView(manager: manager, onCreated: (e) => created = e)),
    ));
    await tester.pump();
    await _tap(tester, 'role-agent');
    await _tap(tester, 'start-button');

    expect(find.byKey(const Key('toast-message')), findsOneWidget);
    expect(created, isNull);
    expect(manager.sessions, isEmpty);

    // 失败后留在创建页，已填参数保留。
    await _type(tester, 'relay-input', 'http://nope');
    await _tap(tester, 'start-button');
    expect(manager.sessions, isEmpty);
    expect(find.byKey(const Key('toast-message')), findsOneWidget);
    expect(find.byKey(const Key('relay-input')), findsOneWidget);

    await _type(tester, 'relay-input', 'ws://127.0.0.1:8091');
    await _tap(tester, 'start-button');
    expect(created, isNotNull);
    expect(manager.sessions.length, 1);
  });

  testWidgets('controller config and run views build', (tester) async {
    await tester.binding.setSurfaceSize(const Size(1100, 720));
    final c = ControllerController();
    addTearDown(c.dispose);

    await tester.pumpWidget(MaterialApp(
      theme: buildTheme(),
      home: Scaffold(body: ControllerConfigView(controller: c)),
    ));
    await tester.pump();
    expect(find.byKey(const Key('controller-code-input')), findsOneWidget);
    expect(find.byKey(const Key('controller-start')), findsOneWidget);

    c.state.status = SessionStatus.paired;
    c.state.sessionName = 'box';
    c.state.sid = '9f3a2b';
    c.state.host = 'workstation';
    c.state.os = 'windows';
    c.state.arch = 'amd64';
    c.state.mode = 'gui';
    c.state.shell = 'powershell';
    c.state.ttlLeftSec = 3600;
    c.logs.add(LogEvent(DateTime.now(), LogTag.input, 'injected=2 · 5ms',
        purpose: 'open the terminal and focus the prompt'));
    c.logs.add(LogEvent(DateTime.now(), LogTag.screen, 'capture level=0 · 1280x720'));
    c.notifyListeners();

    await tester.pumpWidget(MaterialApp(
      theme: buildTheme(),
      home: Scaffold(body: ControllerRunView(controller: c)),
    ));
    await tester.pump();
    expect(find.byKey(const Key('session-name')), findsOneWidget);
    expect(find.byKey(const Key('log-purpose')), findsOneWidget);
    expect(find.textContaining('open the terminal'), findsOneWidget);
    expect(find.byKey(const Key('copy-skill')), findsOneWidget);
  });
}
