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
import 'package:tether_desktop_gui/ui/kit.dart';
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
  Future<void> spawn(
    String binary,
    List<String> args,
    Map<String, String> env,
  ) async {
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
    required this.drafts,
    required this.selectedDraft,
    required this.onSelect,
    required this.onSelectDraft,
    required this.onOpenCreate,
    required this.onDiscardDraft,
    required this.onCreated,
    required this.onDraftRoleChanged,
  });

  final SessionManager manager;
  final ValueNotifier<String?> selected;
  final ValueNotifier<List<SessionDraft>> drafts;
  final ValueNotifier<String?> selectedDraft;
  final ValueChanged<String?> onSelect;
  final ValueChanged<String> onSelectDraft;
  final VoidCallback onOpenCreate;
  final ValueChanged<String> onDiscardDraft;
  final void Function(String draftId, SessionEntry entry) onCreated;
  final void Function(String draftId, ClientRole? role) onDraftRoleChanged;

  @override
  Widget build(BuildContext context) =>
      ValueListenableBuilder<List<SessionDraft>>(
        valueListenable: drafts,
        builder: (context, drafts, _) => ValueListenableBuilder<String?>(
          valueListenable: selectedDraft,
          builder: (context, draftId, _) => ValueListenableBuilder<String?>(
            valueListenable: selected,
            builder: (context, sel, _) => SessionTabsView(
              manager: manager,
              selectedId: sel,
              onSelect: onSelect,
              drafts: drafts,
              selectedDraftId: draftId,
              onSelectDraft: onSelectDraft,
              onOpenCreate: onOpenCreate,
              onDiscardDraft: onDiscardDraft,
              onCreated: onCreated,
              onDraftRoleChanged: onDraftRoleChanged,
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
  late ValueNotifier<List<SessionDraft>> drafts;
  late ValueNotifier<String?> selectedDraft;
  var opened = 0;
  var discarded = 0;
  var draftSeq = 0;
  SessionEntry? created;

  ClientRole? draftRole([String? id]) {
    final draftId = id ?? selectedDraft.value;
    for (final draft in drafts.value) {
      if (draft.id == draftId) return draft.role;
    }
    return null;
  }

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
    drafts = ValueNotifier<List<SessionDraft>>([]);
    selectedDraft = ValueNotifier<String?>(null);
    opened = 0;
    discarded = 0;
    draftSeq = 0;
    created = null;
  });

  tearDown(() {
    selected.dispose();
    drafts.dispose();
    selectedDraft.dispose();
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

  void openDraft() {
    opened++;
    final draft = SessionDraft(id: 'draft-${++draftSeq}');
    drafts.value = [...drafts.value, draft];
    selectedDraft.value = draft.id;
  }

  void discardDraft(String id) {
    discarded++;
    drafts.value = drafts.value.where((d) => d.id != id).toList();
    if (selectedDraft.value == id) {
      selectedDraft.value = drafts.value.isEmpty ? null : drafts.value.first.id;
    }
  }

  Future<void> pumpTabs(
    WidgetTester tester, {
    Size size = const Size(1400, 900),
  }) async {
    await tester.binding.setSurfaceSize(size);
    await tester.pumpWidget(
      MaterialApp(
        theme: buildTheme(),
        home: Scaffold(
          body: _Harness(
            manager: manager,
            selected: selected,
            drafts: drafts,
            selectedDraft: selectedDraft,
            onSelect: (id) {
              selectedDraft.value = null;
              selected.value = id;
            },
            onSelectDraft: (id) => selectedDraft.value = id,
            onOpenCreate: openDraft,
            onDiscardDraft: discardDraft,
            onCreated: (draftId, e) {
              created = e;
              selected.value = e.id;
              selectedDraft.value = null;
              drafts.value = drafts.value
                  .where((d) => d.id != draftId)
                  .toList();
            },
            onDraftRoleChanged: (id, role) {
              drafts.value = [
                for (final draft in drafts.value)
                  if (draft.id == id)
                    SessionDraft(id: id, role: role)
                  else
                    draft,
              ];
            },
          ),
        ),
      ),
    );
    await tester.pump();
  }

  testWidgets(
    'every tab shows index, status dot, name and mode; detail head keeps remove',
    (tester) async {
      tearDownInBody();
      await pumpTabs(tester);

      final e = manager.createAgent(
        name: 'box',
        relay: 'ws://127.0.0.1:8091',
        long: true,
      );
      selected.value = e.id;
      await manager.start(e.id);
      hostOf(factory, 0).emit('[paired] session abcdef1234 established');
      await tester.pump();

      final tab = find.byKey(Key('session-tab-${e.id}'));
      expect(tab, findsOneWidget);
      expect(
        find.descendant(of: tab, matching: find.text('1')),
        findsOneWidget,
      );
      expect(
        find.descendant(of: tab, matching: find.text('box')),
        findsOneWidget,
      );
      expect(
        find.descendant(of: tab, matching: find.textContaining('长期')),
        findsOneWidget,
      );
      // 元信息在详情头：relay 尾段 + sid 前 8 位。
      expect(find.textContaining('127.0.0.1:8091'), findsWidgets);
      expect(find.textContaining('abcdef12'), findsWidgets);
      // 任意状态都保留 tab 关闭入口；点击立即移除，存活在后台停止。
      expect(
        find.descendant(of: tab, matching: find.byType(GestureDetector)),
        findsOneWidget,
      );
      final close = find.byKey(Key('session-close-${e.id}'));
      expect(close, findsOneWidget);
      expect(
        tester
            .widget<Text>(find.descendant(of: close, matching: find.text('×')))
            .style
            ?.fontSize,
        14,
      );
      expect(find.byKey(const Key('detail-restart')), findsNothing);
      expect(find.byKey(const Key('detail-start')), findsNothing);
      expect(find.byKey(const Key('detail-remove')), findsOneWidget);
      final head = tester.getRect(find.byKey(const Key('detail-head')));
      final remove = tester.getRect(find.byKey(const Key('detail-remove')));
      expect(remove.right, moreOrLessEquals(head.right - 14));
      expect(find.byKey(const Key('stop-button')), findsOneWidget);

      await _tap(tester, find.byKey(Key('session-close-${e.id}')));
      expect(hostOf(factory, 0).killed, isTrue);
      expect(manager.sessions, isEmpty);

      await tester.pumpWidget(const SizedBox());
      await tester.pump();
    },
  );

  testWidgets('controller close removes the tab without showing stopping', (
    tester,
  ) async {
    tearDownInBody();
    await pumpTabs(tester);

    final e = manager.createController(name: 'remote', code: 'ABCD-1234');
    e.controller!.state.sid = 'abcdef1234';
    e.controller!.state.status = SessionStatus.paired;
    selected.value = e.id;
    await tester.pump();

    await tester.tap(find.byKey(Key('session-close-${e.id}')));

    expect(manager.byId(e.id), isNull);
    expect(find.text('停止中'), findsNothing);
    await tester.pump();
    expect(find.byKey(Key('session-tab-${e.id}')), findsNothing);

    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets('controller mode badge waits for the agent report', (tester) async {
    tearDownInBody();
    await pumpTabs(tester);

    final e = manager.createController(name: 'remote', code: 'ABCD-1234');
    selected.value = e.id;
    await tester.pump();
    expect(e.effectiveLong, isNull);
    expect(find.text('由被控端决定'), findsWidgets);

    e.controller!.remoteLong = true;
    e.controller!.remoteLongKnown = true;
    e.controller!.notifyListeners();
    await tester.pump();
    expect(find.text('长期'), findsWidgets);
    expect(find.text('由被控端决定'), findsNothing);

    e.controller!.remoteLong = false;
    e.controller!.state.ttlLeftSec = 120;
    e.controller!.notifyListeners();
    await tester.pump();
    expect(find.textContaining('临时'), findsWidgets);

    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets('agent TTL refreshes in the tab and rail every second', (
    tester,
  ) async {
    tearDownInBody();
    await pumpTabs(tester);

    final e = manager.createAgent(name: 'box', relay: 'ws://127.0.0.1:8091');
    selected.value = e.id;
    await tester.pump();

    String tabMode() => tester
        .widgetList<Text>(
          find.descendant(
            of: find.byKey(Key('session-tab-${e.id}')),
            matching: find.byType(Text),
          ),
        )
        .map((text) => text.data ?? '')
        .firstWhere((text) => text.startsWith('临时'));
    String railValue() => tester
        .widgetList<Text>(
          find.descendant(
            of: find.byKey(const Key('rail-ttl-left')),
            matching: find.byType(Text),
          ),
        )
        .last
        .data!;

    expect(railValue(), '未开始');
    expect(find.text('00:00'), findsNothing);

    final agent = e.agent!;
    agent.state.status = SessionStatus.paired;
    agent.state.ttl = const Duration(minutes: 2);
    agent.state.startedAt = DateTime.now();
    agent.notifyListeners();
    await tester.pump();

    final tabBefore = tabMode();
    final railBefore = railValue();
    expect(tabBefore, '临时 $railBefore');
    expect(tabBefore, isNot('临时 2h'));

    await tester.runAsync(
      () => Future<void>.delayed(const Duration(milliseconds: 1100)),
    );
    await tester.pump(const Duration(seconds: 1));

    expect(railValue(), isNot(railBefore));
    expect(tabMode(), '临时 ${railValue()}');
    expect(tabMode(), isNot(tabBefore));

    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets('detail head keeps only remove across the status matrix', (
    tester,
  ) async {
    tearDownInBody();
    await pumpTabs(tester);

    final entries = [
      manager.createAgent(name: 'agent', relay: 'ws://127.0.0.1:8091'),
      manager.createController(name: 'controller', code: 'ABCD-1234'),
    ];

    for (final e in entries) {
      selected.value = e.id;
      for (final status in SessionStatus.values) {
        if (e.isAgent) {
          e.agent!.state.status = status;
          e.agent!.notifyListeners();
        } else {
          e.controller!.state.status = status;
          e.controller!.notifyListeners();
        }
        await tester.pump();

        final buttons = tester
            .widgetList<KBtn>(
              find.descendant(
                of: find.byKey(const Key('detail-head')),
                matching: find.byType(KBtn),
              ),
            )
            .toList();
        expect(buttons, hasLength(1), reason: '${e.role} $status');
        expect(buttons.single.label, '移除');
        expect(
          buttons.single.onTap != null,
          status != SessionStatus.stopping,
          reason: '${e.role} $status remove',
        );
        expect(find.byKey(const Key('detail-start')), findsNothing);
        expect(find.byKey(const Key('detail-restart')), findsNothing);
        final close = tester.widget<GestureDetector>(
          find.byKey(Key('session-close-${e.id}')),
        );
        expect(
          close.onTap != null,
          status != SessionStatus.stopping,
          reason: '${e.role} $status tab close',
        );
      }
    }

    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets(
    'tabs use contiguous rectangles with separators and a filled selection',
    (tester) async {
      tearDownInBody();
      await pumpTabs(tester);

      final a = manager.createAgent(name: 'a', relay: 'ws://127.0.0.1:8091');
      final b = manager.createAgent(name: 'b', relay: 'ws://127.0.0.1:8091');
      selected.value = b.id;
      await tester.pump();

      BoxDecoration decorationOf(SessionEntry e) {
        final tab = find.byKey(Key('session-tab-${e.id}'));
        final box = tester.widget<Container>(
          find.descendant(of: tab, matching: find.byType(Container)).first,
        );
        return box.decoration! as BoxDecoration;
      }

      final inactive = decorationOf(a);
      final active = decorationOf(b);
      expect(inactive.color, C.panel);
      expect(active.color, C.panel2);
      expect((inactive.border! as Border).right.color, C.line);
      expect((active.border! as Border).right.color, C.line);
      expect((active.border! as Border).bottom.color, roleColor(b.role));
      expect((active.border! as Border).bottom.width, 2);
      expect(
        tester.getTopRight(find.byKey(Key('session-tab-${a.id}'))).dx,
        moreOrLessEquals(
          tester.getTopLeft(find.byKey(Key('session-tab-${b.id}'))).dx,
        ),
      );

      await tester.pumpWidget(const SizedBox());
      await tester.pump();
    },
  );

  testWidgets('the rail action only touches the selected session', (
    tester,
  ) async {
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

  testWidgets(
    'selecting a tab fills the detail pane and 移除 drops the session',
    (tester) async {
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
    },
  );

  testWidgets(
    'an unstarted selected tab close removes it without starting it',
    (tester) async {
      tearDownInBody();
      await pumpTabs(tester);

      final e = manager.createAgent(name: 'box', relay: 'ws://127.0.0.1:8091');
      selected.value = e.id;
      await tester.pump();

      await _tap(tester, find.byKey(Key('session-close-${e.id}')));
      expect(manager.sessions, isEmpty);
      expect(find.byKey(const Key('detail-empty')), findsOneWidget);
      expect(factory.hosts.where((h) => h.args.isNotEmpty), isEmpty);

      await tester.pumpWidget(const SizedBox());
      await tester.pump();
    },
  );

  testWidgets(
    'closing an unselected unstarted tab preserves the current selection',
    (tester) async {
      tearDownInBody();
      await pumpTabs(tester);

      final a = manager.createAgent(name: 'a', relay: 'ws://127.0.0.1:8091');
      final b = manager.createAgent(
        name: 'b',
        relay: 'ws://127.0.0.1:8091',
        long: true,
      );
      selected.value = b.id;
      await tester.pump();

      await _tap(tester, find.byKey(Key('session-close-${a.id}')));
      expect(manager.byId(a.id), isNull);
      expect(manager.byId(b.id), same(b));
      expect(selected.value, b.id);
      expect(factory.hosts.where((h) => h.args.isNotEmpty), isEmpty);

      await tester.pumpWidget(const SizedBox());
      await tester.pump();
    },
  );

  testWidgets(
    'multiple unconfigured drafts stay independent and the last × does not recreate one',
    (tester) async {
      tearDownInBody();
      openDraft();
      await pumpTabs(tester);

      expect(find.byKey(const Key('empty-title')), findsNothing);
      expect(find.byKey(const Key('new-session-button')), findsOneWidget);
      expect(find.byKey(const Key('session-index')), findsNothing);
      expect(find.byKey(const Key('session-tab-draft-1')), findsOneWidget);
      expect(find.byKey(const Key('role-agent')), findsOneWidget);
      expect(find.byKey(const Key('role-controller')), findsOneWidget);
      final draftClose = find.byKey(const Key('draft-discard-draft-1'));
      expect(
        tester
            .widget<Text>(
              find.descendant(of: draftClose, matching: find.text('×')),
            )
            .style
            ?.fontSize,
        14,
      );

      // 第一张草稿尚未选身份，也能新增第二张；两张角色互不影响。
      await _tap(tester, find.byKey(const Key('new-session-button')));
      expect(opened, 2);
      expect(find.byKey(const Key('session-tab-draft-1')), findsOneWidget);
      expect(find.byKey(const Key('session-tab-draft-2')), findsOneWidget);
      expect(draftRole('draft-1'), isNull);
      expect(draftRole('draft-2'), isNull);

      await _tap(tester, find.byKey(const Key('role-agent')));
      expect(draftRole('draft-2'), ClientRole.agent);
      expect(draftRole('draft-1'), isNull);
      await _tap(tester, find.byKey(const Key('session-tab-draft-1')));
      expect(find.byKey(const Key('role-choice')), findsOneWidget);
      await _tap(tester, find.byKey(const Key('session-tab-draft-2')));
      expect(find.byKey(const Key('relay-input')), findsOneWidget);

      // 关闭未选中的第一张不打断第二张；最后一张关闭后由应用层退出，不自动补草稿。
      await _tap(tester, find.byKey(const Key('draft-discard-draft-1')));
      expect(selectedDraft.value, 'draft-2');
      expect(find.byKey(const Key('session-tab-draft-2')), findsOneWidget);
      await _tap(tester, find.byKey(const Key('draft-discard-draft-2')));
      expect(find.byKey(const Key('session-tab-draft-2')), findsNothing);
      expect(find.byKey(const Key('new-session-button')), findsOneWidget);
      expect(drafts.value, isEmpty);
      expect(opened, 2);

      await tester.pumpWidget(const SizedBox());
      await tester.pump();
    },
  );

  testWidgets(
    'the dark create plus follows the last tab and scrolls with the strip',
    (tester) async {
      tearDownInBody();
      await pumpTabs(tester, size: const Size(900, 700));
      final cell = find.byKey(const Key('new-session-button'));
      final plus = tester.widget<Text>(
        find.descendant(of: cell, matching: find.text('＋')),
      );
      expect(plus.style?.color, C.dim);

      final ids = <String>[];
      for (var i = 0; i < 6; i++) {
        ids.add(
          manager.createAgent(name: 'box$i', relay: 'ws://127.0.0.1:8091').id,
        );
      }
      selected.value = ids.first;
      await tester.pump();
      final last = find.byKey(Key('session-tab-${ids.last}'));
      expect(
        tester.getTopLeft(cell).dx,
        moreOrLessEquals(tester.getTopRight(last).dx),
      );
      final plusLeft = tester.getTopLeft(cell).dx;
      expect(find.byKey(const Key('session-index')), findsNothing);

      // 「＋」随 tab 区滚动。
      final hscroll = find.byWidgetPredicate(
        (w) =>
            w is SingleChildScrollView && w.scrollDirection == Axis.horizontal,
      );
      await tester.drag(hscroll, const Offset(-400, 0));
      await tester.pump();
      expect(tester.getTopLeft(cell).dx, lessThan(plusLeft));

      await _tap(tester, cell);
      await tester.pump();
      final draft = find.byKey(const Key('session-tab-draft-1'));
      expect(draft, findsOneWidget);
      expect(cell, findsOneWidget);
      expect(
        tester.getTopLeft(cell).dx,
        moreOrLessEquals(tester.getTopRight(draft).dx, epsilon: 0.001),
      );

      await tester.pumpWidget(const SizedBox());
      await tester.pump();
    },
  );

  testWidgets('the button adds independent drafts and a tab click keeps them', (
    tester,
  ) async {
    tearDownInBody();
    await pumpTabs(tester);
    final e = manager.createAgent(name: 'box', relay: 'ws://127.0.0.1:8091');
    selected.value = e.id;
    await tester.pump();

    await _tap(tester, find.byKey(const Key('new-session-button')));
    expect(opened, 1);
    expect(find.byKey(const Key('session-tab-draft-1')), findsOneWidget);
    expect(find.byKey(const Key('role-agent')), findsOneWidget);
    expect(find.byKey(const Key('detail-name')), findsNothing);
    // 草稿是唯一选中 tab。
    final draft = tester.widget<Semantics>(
      find
          .ancestor(
            of: find.byKey(const Key('session-tab-draft-1')),
            matching: find.byType(Semantics),
          )
          .first,
    );
    expect(draft.properties.selected, isTrue);

    // 再次点「＋」新增第二张草稿；第一张的身份与表单仍独立保留。
    await _tap(tester, find.byKey(const Key('role-agent')));
    expect(draftRole(), ClientRole.agent);
    expect(find.byKey(const Key('role-choice')), findsNothing);
    expect(find.byKey(const Key('new-session-button')), findsOneWidget);
    expect(find.byKey(const Key('session-tab-draft-1')), findsOneWidget);
    await _tap(tester, find.byKey(const Key('new-session-button')));
    expect(opened, 2);
    expect(find.byKey(const Key('session-tab-draft-1')), findsOneWidget);
    expect(find.byKey(const Key('session-tab-draft-2')), findsOneWidget);
    expect(draftRole('draft-1'), ClientRole.agent);
    expect(draftRole(), isNull);
    expect(find.byKey(const Key('role-choice')), findsOneWidget);

    // 切到真实会话：详情回来，两张草稿都保留；点第一张可切回原表单。
    await _tap(tester, find.byKey(Key('session-tab-${e.id}')));
    expect(selected.value, e.id);
    expect(find.byKey(const Key('detail-name')), findsOneWidget);
    expect(find.byKey(const Key('session-tab-draft-1')), findsOneWidget);
    expect(find.byKey(const Key('session-tab-draft-2')), findsOneWidget);
    await _tap(tester, find.byKey(const Key('session-tab-draft-1')));
    expect(find.byKey(const Key('detail-name')), findsNothing);
    expect(find.byKey(const Key('agent-name-input')), findsOneWidget);

    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets(
    'the draft name follows its role color and × discards with fallback',
    (tester) async {
      tearDownInBody();
      await pumpTabs(tester);
      final e = manager.createAgent(name: 'box', relay: 'ws://127.0.0.1:8091');
      selected.value = e.id;
      await tester.pump();

      Text draftName() => tester.widget<Text>(
        find.descendant(
          of: find.byKey(const Key('session-tab-draft-1')),
          matching: find.text('新会话'),
        ),
      );

      await _tap(tester, find.byKey(const Key('new-session-button')));
      expect(draftName().style?.color, C.faint);
      await _tap(tester, find.byKey(const Key('role-agent')));
      expect(draftName().style?.color, roleColor(ClientRole.agent));
      // 表单里返回重选身份 → 中性色。
      await _tap(tester, find.byKey(const Key('role-back')));
      expect(draftRole(), isNull);
      expect(draftName().style?.color, C.faint);
      await _tap(tester, find.byKey(const Key('role-controller')));
      expect(draftName().style?.color, roleColor(ClientRole.controller));

      // × 丢弃：草稿消失，回落到第一条真实会话。
      await _tap(tester, find.byKey(const Key('draft-discard-draft-1')));
      expect(discarded, 1);
      expect(find.byKey(const Key('session-tab-draft-1')), findsNothing);
      expect(find.byKey(const Key('new-session-button')), findsOneWidget);
      expect(find.byKey(const Key('detail-name')), findsOneWidget);
      expect(selected.value, e.id);

      await tester.pumpWidget(const SizedBox());
      await tester.pump();
    },
  );

  testWidgets(
    'a successful create converts only its own draft and preserves the others',
    (tester) async {
      tearDownInBody();
      await pumpTabs(tester);

      await _tap(tester, find.byKey(const Key('new-session-button')));
      await _tap(tester, find.byKey(const Key('role-agent')));
      await tester.enterText(
        find.byKey(const Key('relay-input')),
        'ws://127.0.0.1:8091',
      );
      await tester.pump();
      await _tap(tester, find.byKey(const Key('new-session-button')));
      expect(find.byKey(const Key('session-tab-draft-2')), findsOneWidget);
      expect(find.byKey(const Key('role-choice')), findsOneWidget);
      await _tap(tester, find.byKey(const Key('session-tab-draft-1')));
      expect(find.text('ws://127.0.0.1:8091'), findsOneWidget);
      await _tap(tester, find.byKey(const Key('start-button')));

      expect(created, isNotNull);
      expect(find.byKey(const Key('session-tab-draft-1')), findsNothing);
      expect(find.byKey(const Key('session-tab-draft-2')), findsOneWidget);
      expect(find.byKey(const Key('new-session-button')), findsOneWidget);
      expect(find.byKey(Key('session-tab-${created!.id}')), findsOneWidget);
      expect(selected.value, created!.id);
      expect(find.byKey(const Key('detail-name')), findsOneWidget);

      await tester.pumpWidget(const SizedBox());
      await tester.pump();
    },
  );

  testWidgets('keyboard Left / Right / Home / End move the selection', (
    tester,
  ) async {
    tearDownInBody();
    await pumpTabs(tester);
    final ids = <String>[];
    for (var i = 0; i < 3; i++) {
      ids.add(
        manager.createAgent(name: 'k$i', relay: 'ws://127.0.0.1:8091').id,
      );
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

  testWidgets(
    'quota lives in the status bar and the budget warnbar appears after thirty creates',
    (tester) async {
      tearDownInBody();
      await pumpTabs(tester);

      expect(find.byKey(const Key('quota-hint')), findsOneWidget);
      expect(find.byKey(const Key('quota-risk')), findsNothing);

      for (var i = 0; i < 29; i++) {
        manager.createAgent(name: 'a$i', relay: 'ws://127.0.0.1:8091');
      }
      // 预算 warnbar 挂在选中会话的详情区。
      selected.value = manager.sessions.first.id;
      await tester.pump();
      expect(find.byKey(const Key('quota-risk')), findsNothing);

      manager.createController(name: 'prod', code: 'ABCD-1234');
      await tester.pump();
      expect(find.byKey(const Key('quota-risk')), findsOneWidget);

      await tester.pumpWidget(const SizedBox());
      await tester.pump();
    },
  );

  testWidgets('the log pane sits left of the 256px rail for both roles', (
    tester,
  ) async {
    tearDownInBody();
    await pumpTabs(tester);

    final a = manager.createAgent(
      name: 'alpha',
      relay: 'ws://127.0.0.1:8091',
      long: true,
    );
    selected.value = a.id;
    await tester.pump();
    expect(
      tester.getTopLeft(find.byType(LogView)).dx,
      lessThan(tester.getTopLeft(find.byType(Rail)).dx),
    );
    expect(tester.getSize(find.byType(Rail)).width, kSessionRailWidth);

    final c = manager.createController(
      name: 'beta',
      code: 'ABCD-1234',
      sid: 'abcdef1234',
    );
    selected.value = c.id;
    await tester.pump();
    expect(find.byKey(const Key('detail-start')), findsNothing);
    expect(find.byKey(const Key('detail-restart')), findsNothing);
    expect(find.byKey(const Key('detail-remove')), findsOneWidget);
    expect(find.byKey(const Key('detail-attach')), findsNothing);
    expect(find.text('按 sid 接管'), findsNothing);
    expect(
      tester.getTopLeft(find.byType(LogView)).dx,
      lessThan(tester.getTopLeft(find.byType(ControllerRail)).dx),
    );
    expect(
      tester.getSize(find.byType(ControllerRail)).width,
      kSessionRailWidth,
    );

    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets(
    'a rate-limited session shows a cooldown warnbar until the next pair code',
    (tester) async {
      tearDownInBody();
      await pumpTabs(tester);

      final e = manager.createAgent(
        name: 'box',
        relay: 'ws://127.0.0.1:8091',
        long: true,
      );
      selected.value = e.id;
      await manager.start(e.id);
      await tester.pump();
      expect(find.byKey(const Key('detail-cooldown')), findsNothing);

      hostOf(factory, 0).emit(
        '[pair] relay quota/auth window: '
        'wss: relay error rate_limited: quota (waiting 10m0s, not exiting)',
      );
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
    },
  );
}
