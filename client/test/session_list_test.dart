import 'dart:async';
import 'dart:io';
import 'dart:math';

import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:tether_desktop_gui/agent/models.dart';
import 'package:tether_desktop_gui/agent/process_host.dart';
import 'package:tether_desktop_gui/state/session_manager.dart';
import 'package:tether_desktop_gui/theme.dart';
import 'package:tether_desktop_gui/ui/session_list_view.dart';

/// 不起任何子进程：spawn 只记录 argv。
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

/// 每个会话的普通 host：`hosts[2 * n]`（创建时按顺序各建普通 + 提权两个）。
FakeHost hostOf(HostFactory f, int sessionIndex) => f.hosts[sessionIndex * 2];

class _Harness extends StatefulWidget {
  const _Harness({required this.manager, required this.onNew});

  final SessionManager manager;
  final VoidCallback onNew;

  @override
  State<_Harness> createState() => _HarnessState();
}

class _HarnessState extends State<_Harness> {
  String? _selected;

  @override
  Widget build(BuildContext context) => SessionListView(
        manager: widget.manager,
        selectedId: _selected,
        onSelect: (id) => setState(() => _selected = id),
        onNew: widget.onNew,
      );
}

Future<void> _tap(WidgetTester tester, Finder finder) async {
  await tester.ensureVisible(finder);
  await tester.pump();
  await tester.tap(finder);
  await tester.pump();
}

void main() {
  late Directory home;
  late HostFactory factory;
  late SessionManager manager;

  SessionManager build() => SessionManager(
        home: home.path,
        resolveAgentBinary: () => 'fake/tether-agent',
        // 控制端没有 CLI：只验状态层，不会发起任何 connect。
        resolveCliBinary: () => null,
        hostFactory: factory.call,
        elevatedHostFactory: factory.elevated,
        random: Random(11),
      );

  setUp(() {
    home = Directory.systemTemp.createTempSync('tether-session-list');
    factory = HostFactory();
    manager = build();
  });

  /// 必须在 binding 的 postTest 之前释放（AgentController 起了 1 秒周期 timer）。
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

  Future<void> pumpList(WidgetTester tester, {VoidCallback? onNew}) async {
    await tester.binding.setSurfaceSize(const Size(1400, 900));
    await tester.pumpWidget(MaterialApp(
      theme: buildTheme(),
      home: Scaffold(body: _Harness(manager: manager, onNew: onNew ?? () {})),
    ));
    await tester.pump();
  }

  testWidgets('every row shows role, name, status, mode, relay, sid8 and one action',
      (tester) async {
    tearDownInBody();
    await pumpList(tester);

    final e = manager.createAgent(name: 'box', relay: 'ws://127.0.0.1:8091');
    await manager.start(e.id);
    hostOf(factory, 0).emit('[paired] session abcdef1234 established');
    await tester.pump();

    final row = find.byKey(Key('session-row-${e.id}'));
    expect(row, findsOneWidget);
    expect(find.descendant(of: row, matching: find.text('被控端')), findsOneWidget);
    expect(find.descendant(of: row, matching: find.text('box')), findsOneWidget);
    expect(find.descendant(of: row, matching: find.text('已配对')), findsOneWidget);
    expect(find.descendant(of: row, matching: find.textContaining('临时')), findsOneWidget);
    // 次行元信息：relay 尾段 + sid 前 8 位。
    expect(find.descendant(of: row, matching: find.textContaining('127.0.0.1:8091')),
        findsOneWidget);
    expect(find.descendant(of: row, matching: find.textContaining('abcdef12')), findsOneWidget);

    // 行内只留一个主操作。
    expect(find.descendant(of: row, matching: find.byKey(Key('row-action-${e.id}'))),
        findsOneWidget);
    expect(find.descendant(of: row, matching: find.text('停止')), findsOneWidget);
    expect(find.descendant(of: row, matching: find.text('重启')), findsNothing);
    expect(find.descendant(of: row, matching: find.text('移除')), findsNothing);

    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets('the inline action only touches its own session', (tester) async {
    tearDownInBody();
    await pumpList(tester);

    final a = manager.createAgent(name: 'a', relay: 'ws://127.0.0.1:8091');
    final b = manager.createAgent(name: 'b', relay: 'ws://127.0.0.1:8091');
    await manager.start(a.id);
    await manager.start(b.id);
    hostOf(factory, 0).emit('[paired] session aaaaaaaa established');
    hostOf(factory, 1).emit('[paired] session bbbbbbbb established');
    await tester.pump();
    expect(a.live, isTrue);
    expect(b.live, isTrue);

    await _tap(tester, find.byKey(Key('row-action-${a.id}')));
    expect(a.status, SessionStatus.stopping);
    expect(hostOf(factory, 0).killed, isTrue);
    expect(b.live, isTrue);
    expect(hostOf(factory, 1).killed, isFalse);

    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets('selecting a row fills the detail pane and 移除 drops the session',
      (tester) async {
    tearDownInBody();
    await pumpList(tester);

    final e = manager.createAgent(name: 'box', relay: 'ws://127.0.0.1:8091');
    await tester.pump();
    expect(find.byKey(const Key('detail-empty')), findsOneWidget);

    await _tap(tester, find.byKey(Key('session-row-${e.id}')));
    expect(find.byKey(const Key('detail-empty')), findsNothing);
    expect(find.byKey(const Key('detail-name')), findsOneWidget);
    expect(find.text('box'), findsWidgets);

    await _tap(tester, find.byKey(const Key('detail-remove')));
    expect(manager.sessions, isEmpty);
    expect(find.byKey(Key('session-row-${e.id}')), findsNothing);
    expect(find.byKey(const Key('empty-title')), findsOneWidget);

    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets('the empty state points at 新建会话', (tester) async {
    tearDownInBody();
    var asked = 0;
    await pumpList(tester, onNew: () => asked++);

    expect(find.byKey(const Key('empty-title')), findsOneWidget);
    expect(find.byKey(const Key('new-session-button')), findsOneWidget);
    await _tap(tester, find.byKey(const Key('new-session-button')));
    expect(asked, 1);

    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets('the quota banner warns once three sessions were created in ten minutes',
      (tester) async {
    tearDownInBody();
    await pumpList(tester);

    expect(find.byKey(const Key('quota-banner')), findsOneWidget);
    expect(find.byKey(const Key('quota-risk')), findsNothing);

    manager.createAgent(name: 'a', relay: 'ws://127.0.0.1:8091');
    manager.createAgent(name: 'b', relay: 'ws://127.0.0.1:8091');
    await tester.pump();
    expect(find.byKey(const Key('quota-risk')), findsNothing);

    manager.createController(name: 'prod', code: 'ABCD-1234');
    await tester.pump();
    expect(find.byKey(const Key('quota-risk')), findsOneWidget);

    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets('a rate-limited session shows a cooldown hint until the next pair code',
      (tester) async {
    tearDownInBody();
    await pumpList(tester);

    final e = manager.createAgent(name: 'box', relay: 'ws://127.0.0.1:8091');
    await manager.start(e.id);
    await tester.pump();
    expect(find.byKey(Key('row-cooldown-${e.id}')), findsNothing);

    hostOf(factory, 0).emit('[pair] relay quota/auth window: '
        'wss: relay error rate_limited: quota (waiting 10m0s, not exiting)');
    await tester.pump();
    expect(e.agent!.state.status, SessionStatus.retrying);
    expect(find.byKey(Key('row-cooldown-${e.id}')), findsOneWidget);
    expect(find.textContaining('冷却'), findsWidgets);

    // 下一轮配对码出现即解除冷却。
    hostOf(factory, 0).emit('  PAIR CODE:  ABCD-1234');
    await tester.pump();
    await tester.pump();
    expect(e.agent!.state.cooldownUntil, isNull);
    expect(find.byKey(Key('row-cooldown-${e.id}')), findsNothing);

    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });
}
