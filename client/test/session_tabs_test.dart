import 'dart:async';
import 'dart:io';
import 'dart:math';

import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:tether_desktop_gui/agent/models.dart';
import 'package:tether_desktop_gui/agent/process_host.dart';
import 'package:tether_desktop_gui/state/session_manager.dart';
import 'package:tether_desktop_gui/theme.dart';
import 'package:tether_desktop_gui/ui/controller_rail.dart';
import 'package:tether_desktop_gui/ui/log_view.dart';
import 'package:tether_desktop_gui/ui/rail.dart';
import 'package:tether_desktop_gui/ui/session_common.dart';
import 'package:tether_desktop_gui/ui/session_tabs_view.dart';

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

class _Harness extends StatelessWidget {
  const _Harness({
    required this.manager,
    required this.selected,
    required this.creating,
    required this.draftOpen,
    required this.createRole,
    required this.draftSeq,
    required this.onSelect,
    required this.onOpenCreate,
    required this.onDiscardDraft,
    required this.onCreated,
  });

  final SessionManager manager;
  final ValueNotifier<String?> selected;
  final ValueNotifier<bool> creating;
  final ValueNotifier<bool> draftOpen;
  final ValueNotifier<ClientRole?> createRole;
  final int Function() draftSeq;
  final ValueChanged<String?> onSelect;
  final VoidCallback onOpenCreate;
  final VoidCallback onDiscardDraft;
  final ValueChanged<SessionEntry> onCreated;

  @override
  Widget build(BuildContext context) => ValueListenableBuilder<bool>(
        valueListenable: draftOpen,
        builder: (context, draftOpen, _) => ValueListenableBuilder<bool>(
          valueListenable: creating,
          builder: (context, creating, _) => ValueListenableBuilder<ClientRole?>(
            valueListenable: createRole,
            builder: (context, role, _) => ValueListenableBuilder<String?>(
              valueListenable: selected,
              builder: (context, sel, _) => SessionTabsView(
                manager: manager,
                selectedId: sel,
                onSelect: onSelect,
                creating: creating,
                draftOpen: draftOpen,
                draftRole: role,
                draftSeq: draftSeq(),
                onOpenCreate: onOpenCreate,
                onDiscardDraft: onDiscardDraft,
                onCreated: onCreated,
                onDraftRoleChanged: (r) => createRole.value = r,
              ),
            ),
          ),
        ),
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
  late ValueNotifier<String?> selected;
  late ValueNotifier<bool> creating;
  late ValueNotifier<bool> draftOpen;
  late ValueNotifier<ClientRole?> createRole;
  var opened = 0;
  var discarded = 0;
  var draftSeq = 0;
  SessionEntry? created;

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
    home = Directory.systemTemp.createTempSync('tether-session-tabs');
    factory = HostFactory();
    manager = build();
    selected = ValueNotifier<String?>(null);
    creating = ValueNotifier<bool>(false);
    draftOpen = ValueNotifier<bool>(false);
    createRole = ValueNotifier<ClientRole?>(null);
    opened = 0;
    discarded = 0;
    draftSeq = 0;
    created = null;
  });

  tearDown(() {
    selected.dispose();
    creating.dispose();
    draftOpen.dispose();
    createRole.dispose();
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

  Future<void> pumpTabs(WidgetTester tester, {Size size = const Size(1400, 900)}) async {
    await tester.binding.setSurfaceSize(size);
    await tester.pumpWidget(MaterialApp(
      theme: buildTheme(),
      home: Scaffold(
        body: _Harness(
          manager: manager,
          selected: selected,
          creating: creating,
          draftOpen: draftOpen,
          createRole: createRole,
          draftSeq: () => draftSeq,
          onSelect: (id) {
            creating.value = false;
            selected.value = id;
          },
          onOpenCreate: () {
            opened++;
            // 与 main.dart 一致：已有草稿仅选中，不重置身份与表单。
            if (!draftOpen.value) {
              draftSeq++;
              createRole.value = null;
              draftOpen.value = true;
            }
            creating.value = true;
          },
          onDiscardDraft: () {
            discarded++;
            createRole.value = null;
            if (manager.sessions.isEmpty) {
              draftSeq++;
              selected.value = null;
              draftOpen.value = true;
              creating.value = true;
            } else {
              draftOpen.value = false;
              creating.value = false;
              if (selected.value == null || manager.byId(selected.value!) == null) {
                selected.value = manager.sessions.first.id;
              }
            }
          },
          onCreated: (e) {
            created = e;
            selected.value = e.id;
            creating.value = false;
            draftOpen.value = false;
            createRole.value = null;
          },
        ),
      ),
    ));
    await tester.pump();
  }

  testWidgets('every tab shows index, status dot, name and mode; detail head holds the actions',
      (tester) async {
    tearDownInBody();
    await pumpTabs(tester);

    final e = manager.createAgent(name: 'box', relay: 'ws://127.0.0.1:8091', long: true);
    selected.value = e.id;
    await manager.start(e.id);
    hostOf(factory, 0).emit('[paired] session abcdef1234 established');
    await tester.pump();

    final tab = find.byKey(Key('session-tab-${e.id}'));
    expect(tab, findsOneWidget);
    expect(find.descendant(of: tab, matching: find.text('1')), findsOneWidget);
    expect(find.descendant(of: tab, matching: find.text('box')), findsOneWidget);
    expect(find.descendant(of: tab, matching: find.textContaining('长期')), findsOneWidget);
    // 元信息在详情头：relay 尾段 + sid 前 8 位。
    expect(find.textContaining('127.0.0.1:8091'), findsWidgets);
    expect(find.textContaining('abcdef12'), findsWidgets);
    // 动作收进详情头与右栏，tab 内不再有行内按钮（key 在 tab 自身手势上）。
    expect(find.descendant(of: tab, matching: find.byType(GestureDetector)), findsNothing);
    expect(find.byKey(const Key('detail-restart')), findsOneWidget);
    expect(find.byKey(const Key('detail-remove')), findsOneWidget);
    expect(find.byKey(const Key('stop-button')), findsOneWidget);

    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets('the rail action only touches the selected session', (tester) async {
    tearDownInBody();
    await pumpTabs(tester);

    final a = manager.createAgent(name: 'a', relay: 'ws://127.0.0.1:8091');
    final b = manager.createAgent(name: 'b', relay: 'ws://127.0.0.1:8091');
    await manager.start(a.id);
    await manager.start(b.id);
    hostOf(factory, 0).emit('[paired] session aaaaaaaa established');
    hostOf(factory, 1).emit('[paired] session bbbbbbbb established');
    selected.value = a.id;
    await tester.pump();
    expect(a.live, isTrue);
    expect(b.live, isTrue);

    await _tap(tester, find.byKey(const Key('stop-button')));
    expect(a.status, SessionStatus.stopping);
    expect(hostOf(factory, 0).killed, isTrue);
    expect(b.live, isTrue);
    expect(hostOf(factory, 1).killed, isFalse);

    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets('selecting a tab fills the detail pane and 移除 drops the session', (tester) async {
    tearDownInBody();
    await pumpTabs(tester);

    final e = manager.createAgent(name: 'box', relay: 'ws://127.0.0.1:8091');
    await tester.pump();
    expect(find.byKey(const Key('detail-name')), findsNothing);

    await _tap(tester, find.byKey(Key('session-tab-${e.id}')));
    expect(selected.value, e.id);
    expect(find.byKey(const Key('detail-name')), findsOneWidget);
    expect(find.text('box'), findsWidgets);

    await _tap(tester, find.byKey(const Key('detail-remove')));
    expect(manager.sessions, isEmpty);
    expect(find.byKey(Key('session-tab-${e.id}')), findsNothing);
    expect(find.byKey(const Key('detail-empty')), findsOneWidget);
    expect(find.byKey(const Key('empty-title')), findsNothing);

    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets('zero sessions keep a selected draft and never render the old empty state',
      (tester) async {
    tearDownInBody();
    draftOpen.value = true;
    creating.value = true;
    await pumpTabs(tester);

    expect(find.byKey(const Key('empty-title')), findsNothing);
    expect(find.byKey(const Key('new-session-button')), findsOneWidget);
    expect(find.byKey(const Key('session-index')), findsNothing);
    expect(find.byKey(const Key('session-tab-draft')), findsOneWidget);
    expect(
        find.descendant(
            of: find.byKey(const Key('session-tab-draft')), matching: find.text('未创建')),
        findsNothing);
    expect(find.byKey(const Key('role-agent')), findsOneWidget);
    expect(find.byKey(const Key('role-controller')), findsOneWidget);

    // 首个草稿后也保留「＋」，但点击只选中现有草稿，不新增或重置。
    await _tap(tester, find.byKey(const Key('new-session-button')));
    expect(opened, 1);
    expect(find.byKey(const Key('session-tab-draft')), findsOneWidget);
    expect(createRole.value, isNull);

    await _tap(tester, find.byKey(const Key('role-agent')));
    expect(createRole.value, ClientRole.agent);
    // 丢弃唯一草稿会重置为一个新草稿，不再回到「还没有会话」。
    await _tap(tester, find.byKey(const Key('draft-discard')));
    expect(find.byKey(const Key('session-tab-draft')), findsOneWidget);
    expect(find.byKey(const Key('new-session-button')), findsOneWidget);
    expect(find.byKey(const Key('role-agent')), findsOneWidget);
    expect(createRole.value, isNull);
    expect(find.byKey(const Key('empty-title')), findsNothing);

    await _tap(tester, find.byKey(const Key('role-controller')));
    expect(createRole.value, ClientRole.controller);
    await _tap(tester, find.byKey(const Key('draft-discard')));
    expect(find.byKey(const Key('new-session-button')), findsOneWidget);
    expect(opened, 1);
    expect(createRole.value, isNull);
    expect(find.byKey(const Key('session-tab-draft')), findsOneWidget);

    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets('the dark create plus follows the last tab and scrolls with the strip',
      (tester) async {
    tearDownInBody();
    await pumpTabs(tester, size: const Size(900, 700));
    final cell = find.byKey(const Key('new-session-button'));
    final plus = tester.widget<Text>(find.descendant(of: cell, matching: find.text('＋')));
    expect(plus.style?.color, C.dim);

    final ids = <String>[];
    for (var i = 0; i < 6; i++) {
      ids.add(manager.createAgent(name: 'box$i', relay: 'ws://127.0.0.1:8091').id);
    }
    selected.value = ids.first;
    await tester.pump();
    final last = find.byKey(Key('session-tab-${ids.last}'));
    expect(tester.getTopLeft(cell).dx, tester.getTopRight(last).dx + 6);
    final plusLeft = tester.getTopLeft(cell).dx;
    final idxAt = tester.getTopLeft(find.byKey(const Key('session-index')));

    // 「＋」随 tab 区滚动，右侧会话索引保持固定。
    final hscroll = find.byWidgetPredicate(
        (w) => w is SingleChildScrollView && w.scrollDirection == Axis.horizontal);
    await tester.drag(hscroll, const Offset(-400, 0));
    await tester.pump();
    expect(tester.getTopLeft(cell).dx, lessThan(plusLeft));
    expect(tester.getTopLeft(find.byKey(const Key('session-index'))), idxAt);

    await _tap(tester, cell);
    await tester.pump();
    expect(find.byKey(const Key('session-tab-draft')), findsOneWidget);
    expect(cell, findsNothing);

    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets('the button grows a single selected draft; a tab click keeps the draft',
      (tester) async {
    tearDownInBody();
    await pumpTabs(tester);
    final e = manager.createAgent(name: 'box', relay: 'ws://127.0.0.1:8091');
    selected.value = e.id;
    await tester.pump();

    await _tap(tester, find.byKey(const Key('new-session-button')));
    expect(opened, 1);
    expect(find.byKey(const Key('session-tab-draft')), findsOneWidget);
    expect(find.byKey(const Key('role-agent')), findsOneWidget);
    expect(find.byKey(const Key('detail-name')), findsNothing);
    // 草稿是唯一选中 tab。
    final draft = tester.widget<Semantics>(find.ancestor(
        of: find.byKey(const Key('session-tab-draft')),
        matching: find.byType(Semantics)).first);
    expect(draft.properties.selected, isTrue);

    // 草稿存在时隐藏「＋」，不可能再创建或重置第二个草稿。
    await _tap(tester, find.byKey(const Key('role-agent')));
    expect(createRole.value, ClientRole.agent);
    expect(find.byKey(const Key('role-choice')), findsNothing);
    expect(find.byKey(const Key('new-session-button')), findsNothing);
    expect(find.byKey(const Key('session-tab-draft')), findsOneWidget);
    expect(createRole.value, ClientRole.agent);

    // 切到真实会话：详情回来，草稿 tab 保留；点草稿可切回。
    await _tap(tester, find.byKey(Key('session-tab-${e.id}')));
    expect(selected.value, e.id);
    expect(find.byKey(const Key('detail-name')), findsOneWidget);
    expect(find.byKey(const Key('session-tab-draft')), findsOneWidget);
    await _tap(tester, find.byKey(const Key('session-tab-draft')));
    expect(find.byKey(const Key('detail-name')), findsNothing);
    expect(find.byKey(const Key('agent-name-input')), findsOneWidget);

    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets('the draft name follows the role color and × discards with fallback',
      (tester) async {
    tearDownInBody();
    await pumpTabs(tester);
    final e = manager.createAgent(name: 'box', relay: 'ws://127.0.0.1:8091');
    selected.value = e.id;
    await tester.pump();

    Text draftName() => tester.widget<Text>(find.descendant(
        of: find.byKey(const Key('session-tab-draft')), matching: find.text('新会话')));

    await _tap(tester, find.byKey(const Key('new-session-button')));
    expect(draftName().style?.color, C.faint);
    await _tap(tester, find.byKey(const Key('role-agent')));
    expect(draftName().style?.color, roleColor(ClientRole.agent));
    // 表单里返回重选身份 → 中性色。
    await _tap(tester, find.byKey(const Key('role-back')));
    expect(createRole.value, isNull);
    expect(draftName().style?.color, C.faint);
    await _tap(tester, find.byKey(const Key('role-controller')));
    expect(draftName().style?.color, roleColor(ClientRole.controller));

    // × 丢弃：草稿消失，回落到第一条真实会话。
    await _tap(tester, find.byKey(const Key('draft-discard')));
    expect(discarded, 1);
    expect(find.byKey(const Key('session-tab-draft')), findsNothing);
    expect(find.byKey(const Key('new-session-button')), findsOneWidget);
    expect(find.byKey(const Key('detail-name')), findsOneWidget);
    expect(selected.value, e.id);

    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets('a successful create converts the draft tab into the real session tab',
      (tester) async {
    tearDownInBody();
    await pumpTabs(tester);

    await _tap(tester, find.byKey(const Key('new-session-button')));
    await _tap(tester, find.byKey(const Key('role-agent')));
    await tester.enterText(find.byKey(const Key('relay-input')), 'ws://127.0.0.1:8091');
    await tester.pump();
    await _tap(tester, find.byKey(const Key('start-button')));

    expect(created, isNotNull);
    expect(find.byKey(const Key('session-tab-draft')), findsNothing);
    expect(find.byKey(const Key('new-session-button')), findsOneWidget);
    expect(find.byKey(Key('session-tab-${created!.id}')), findsOneWidget);
    expect(selected.value, created!.id);
    expect(find.byKey(const Key('detail-name')), findsOneWidget);

    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets('keyboard Left / Right / Home / End move the selection', (tester) async {
    tearDownInBody();
    await pumpTabs(tester);
    final ids = <String>[];
    for (var i = 0; i < 3; i++) {
      ids.add(manager.createAgent(name: 'k$i', relay: 'ws://127.0.0.1:8091').id);
    }
    selected.value = ids[1];
    await tester.pump();
    await _tap(tester, find.byKey(Key('session-tab-${ids[1]}')));

    await tester.sendKeyEvent(LogicalKeyboardKey.arrowRight);
    await tester.pump();
    expect(selected.value, ids[2]);
    await tester.sendKeyEvent(LogicalKeyboardKey.arrowLeft);
    await tester.pump();
    expect(selected.value, ids[1]);
    await tester.sendKeyEvent(LogicalKeyboardKey.home);
    await tester.pump();
    expect(selected.value, ids.first);
    await tester.sendKeyEvent(LogicalKeyboardKey.end);
    await tester.pump();
    expect(selected.value, ids.last);

    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets('the index menu lists every session and selects one', (tester) async {
    tearDownInBody();
    await pumpTabs(tester);
    final a = manager.createAgent(name: 'alpha', relay: 'ws://127.0.0.1:8091');
    final b = manager.createController(name: 'beta', code: 'ABCD-1234');
    selected.value = a.id;
    await tester.pump();

    await _tap(tester, find.byKey(const Key('session-index')));
    await tester.pumpAndSettle();
    expect(find.textContaining('被控端 alpha'), findsOneWidget);
    expect(find.textContaining('控制端 beta'), findsOneWidget);
    await tester.tap(find.textContaining('控制端 beta'));
    await tester.pumpAndSettle();
    expect(selected.value, b.id);

    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets('quota lives in the status bar and the budget warnbar appears after three creates',
      (tester) async {
    tearDownInBody();
    await pumpTabs(tester);

    expect(find.byKey(const Key('quota-hint')), findsOneWidget);
    expect(find.byKey(const Key('quota-risk')), findsNothing);

    manager.createAgent(name: 'a', relay: 'ws://127.0.0.1:8091');
    manager.createAgent(name: 'b', relay: 'ws://127.0.0.1:8091');
    // 预算 warnbar 挂在选中会话的详情区。
    selected.value = manager.sessions.first.id;
    await tester.pump();
    expect(find.byKey(const Key('quota-risk')), findsNothing);

    manager.createController(name: 'prod', code: 'ABCD-1234');
    await tester.pump();
    expect(find.byKey(const Key('quota-risk')), findsOneWidget);

    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets('the log pane sits left of the 256px rail for both roles', (tester) async {
    tearDownInBody();
    await pumpTabs(tester);

    final a = manager.createAgent(name: 'alpha', relay: 'ws://127.0.0.1:8091', long: true);
    selected.value = a.id;
    await tester.pump();
    expect(tester.getTopLeft(find.byType(LogView)).dx,
        lessThan(tester.getTopLeft(find.byType(Rail)).dx));
    expect(tester.getSize(find.byType(Rail)).width, kSessionRailWidth);

    final c = manager.createController(name: 'beta', code: 'ABCD-1234');
    selected.value = c.id;
    await tester.pump();
    expect(tester.getTopLeft(find.byType(LogView)).dx,
        lessThan(tester.getTopLeft(find.byType(ControllerRail)).dx));
    expect(tester.getSize(find.byType(ControllerRail)).width, kSessionRailWidth);

    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets('a rate-limited session shows a cooldown warnbar until the next pair code',
      (tester) async {
    tearDownInBody();
    await pumpTabs(tester);

    final e = manager.createAgent(name: 'box', relay: 'ws://127.0.0.1:8091', long: true);
    selected.value = e.id;
    await manager.start(e.id);
    await tester.pump();
    expect(find.byKey(const Key('detail-cooldown')), findsNothing);

    hostOf(factory, 0).emit('[pair] relay quota/auth window: '
        'wss: relay error rate_limited: quota (waiting 10m0s, not exiting)');
    await tester.pump();
    expect(e.agent!.state.status, SessionStatus.retrying);
    expect(find.byKey(const Key('detail-cooldown')), findsOneWidget);
    expect(find.textContaining('冷却'), findsWidgets);

    // 下一轮配对码出现即解除冷却。
    hostOf(factory, 0).emit('  PAIR CODE:  ABCD-1234');
    await tester.pump();
    await tester.pump();
    expect(e.agent!.state.cooldownUntil, isNull);
    expect(find.byKey(const Key('detail-cooldown')), findsNothing);

    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });
}