import 'dart:async';
import 'dart:io';
import 'dart:math';

import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:tether_desktop_gui/agent/models.dart';
import 'package:tether_desktop_gui/agent/process_host.dart';
import 'package:tether_desktop_gui/state/session_manager.dart';
import 'package:tether_desktop_gui/theme.dart';
import 'package:tether_desktop_gui/ui/session_create_view.dart';

/// 不起任何子进程：spawn 只记录 argv。
class FakeHost extends ProcessHost {
  final _lines = StreamController<HostLine>.broadcast();
  final _exits = StreamController<int>.broadcast();
  List<String> args = [];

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
  void kill() {}
}

class HostFactory {
  final List<FakeHost> hosts = [];

  FakeHost call() {
    final h = FakeHost();
    hosts.add(h);
    return h;
  }

  FakeHost elevated(String dir) => call();
}

/// 表单区自带滚动，点之前先滚进视口。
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

void main() {
  late Directory home;
  late HostFactory factory;
  late SessionManager manager;

  setUp(() {
    home = Directory.systemTemp.createTempSync('tether-session-create');
    factory = HostFactory();
    manager = SessionManager(
      home: home.path,
      resolveAgentBinary: () => 'fake/tether-agent',
      resolveCliBinary: () => 'fake/tether-control',
      hostFactory: factory.call,
      elevatedHostFactory: factory.elevated,
      random: Random(13),
    );
  });

  void tearDownInBody() {
    addTearDown(() {
      manager.dispose();
      try {
        home.deleteSync(recursive: true);
      } on FileSystemException {
        // 在途 persist() 还占着临时目录；测试已经跑完，忽略即可。
      }
    });
  }

  Future<void> pumpCreate(WidgetTester tester,
      {void Function(SessionEntry)? onCreated}) async {
    await tester.binding.setSurfaceSize(const Size(1180, 720));
    await tester.pumpWidget(MaterialApp(
      theme: buildTheme(),
      home: Scaffold(
          body: SessionCreateView(manager: manager, onCreated: onCreated ?? (_) {})),
    ));
    await tester.pump();
  }

  testWidgets('initialRole preselects the form; null keeps the role choice', (tester) async {
    tearDownInBody();
    await tester.binding.setSurfaceSize(const Size(1180, 720));
    Future<void> pump(ClientRole? role, Key key) async {
      await tester.pumpWidget(MaterialApp(
        theme: buildTheme(),
        home: Scaffold(
          body: SessionCreateView(
            key: key,
            manager: manager,
            initialRole: role,
            onCreated: (_) {},
          ),
        ),
      ));
      await tester.pump();
    }

    await pump(ClientRole.agent, const Key('preselected'));
    expect(find.byKey(const Key('agent-form')), findsOneWidget);
    expect(find.byKey(const Key('role-choice')), findsNothing);
    expect(find.byKey(const Key('role-hint')), findsNothing);

    await pump(null, const Key('fresh'));
    expect(find.byKey(const Key('role-choice')), findsOneWidget);
    expect(find.byKey(const Key('role-hint')), findsOneWidget);
    expect(find.byKey(const Key('agent-form')), findsNothing);

    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets('the agent session mode sits directly below PRIVILEGE in the main form',
      (tester) async {
    tearDownInBody();
    await pumpCreate(tester);
    await _tap(tester, 'role-agent');

    final privilege = tester.getTopLeft(find.byKey(const Key('privilege-user')));
    final mode = tester.getTopLeft(find.byKey(const Key('session-mode-temporary')));
    final name = tester.getTopLeft(find.byKey(const Key('agent-name-input')));
    final advanced = tester.getTopLeft(find.byKey(const Key('advanced-toggle')));

    expect(privilege.dy, lessThan(mode.dy));
    expect(mode.dy, lessThan(name.dy));
    expect(name.dy, lessThan(advanced.dy));
    // 会话模式在主区：高级选项折叠时它仍然可见。
    expect(find.byKey(const Key('pair-ttl-input')), findsNothing);

    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets('the controller session mode sits directly below the session alias',
      (tester) async {
    tearDownInBody();
    await pumpCreate(tester);
    await _tap(tester, 'role-controller');

    final alias = tester.getTopLeft(find.byKey(const Key('controller-name-input')));
    final mode = tester.getTopLeft(find.byKey(const Key('controller-session-mode-temporary')));
    final advanced = tester.getTopLeft(find.byKey(const Key('controller-advanced-toggle')));

    expect(alias.dy, lessThan(mode.dy));
    expect(mode.dy, lessThan(advanced.dy));
    expect(find.byKey(const Key('controller-connect-timeout-input')), findsNothing);

    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets('a long agent session submits -long without -ttl / -idle', (tester) async {
    tearDownInBody();
    SessionEntry? created;
    await pumpCreate(tester, onCreated: (e) => created = e);
    await _tap(tester, 'role-agent');
    await _type(tester, 'relay-input', 'ws://127.0.0.1:8091');
    await _tap(tester, 'session-mode-long');
    await _tap(tester, 'start-button');

    expect(created, isNotNull);
    expect(created!.long, isTrue);

    await manager.start(created!.id);
    final args = factory.hosts.first.args;
    expect(args, contains('-long'));
    expect(args, isNot(contains('-ttl')));
    expect(args, isNot(contains('-idle')));
    expect(args, containsAllInOrder(['-relay', 'ws://127.0.0.1:8091', '-pair-ttl', '5m']));

    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets('a temporary agent session keeps -ttl / -idle and never passes -long',
      (tester) async {
    tearDownInBody();
    SessionEntry? created;
    await pumpCreate(tester, onCreated: (e) => created = e);
    await _tap(tester, 'role-agent');
    await _type(tester, 'relay-input', 'ws://127.0.0.1:8091');
    await _tap(tester, 'advanced-toggle');
    await _type(tester, 'ttl-input', '90m');
    await _type(tester, 'idle-input', '10m');
    await _tap(tester, 'start-button');

    expect(created, isNotNull);
    expect(created!.long, isFalse);

    await manager.start(created!.id);
    final args = factory.hosts.first.args;
    expect(args, containsAllInOrder(['-ttl', '90m', '-idle', '10m']));
    expect(args, isNot(contains('-long')));

    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets('invalid parameters raise the corner toast and never spawn or connect',
      (tester) async {
    tearDownInBody();
    SessionEntry? created;
    await pumpCreate(tester, onCreated: (e) => created = e);
    await _tap(tester, 'role-agent');
    await _tap(tester, 'start-button');

    expect(find.byKey(const Key('toast-message')), findsOneWidget);
    expect(created, isNull);
    expect(manager.sessions, isEmpty);
    expect(factory.hosts.every((h) => h.args.isEmpty), isTrue);

    // 失败后参数保留，仍停在创建页。
    await _type(tester, 'relay-input', 'http://nope');
    await _tap(tester, 'start-button');
    expect(manager.sessions, isEmpty);
    expect(find.byKey(const Key('relay-input')), findsOneWidget);
    expect(find.byKey(const Key('toast-message')), findsOneWidget);

    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets('a controller session is created without connecting', (tester) async {
    tearDownInBody();
    SessionEntry? created;
    await pumpCreate(tester, onCreated: (e) => created = e);
    await _tap(tester, 'role-controller');
    await _type(tester, 'controller-code-input', 'ABCD-1234');
    await _tap(tester, 'controller-session-mode-long');
    await _tap(tester, 'controller-start');

    expect(created, isNotNull);
    expect(created!.isAgent, isFalse);
    expect(created!.long, isTrue);
    expect(created!.controller!.state.status.name, 'config');
    expect(manager.sessions.length, 1);

    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });
}
