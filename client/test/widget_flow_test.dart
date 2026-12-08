import 'dart:async';
import 'dart:io';

import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:tether_desktop_gui/agent/models.dart';
import 'package:tether_desktop_gui/agent/process_host.dart';
import 'package:tether_desktop_gui/main.dart';
import 'package:tether_desktop_gui/state/session_manager.dart';

class FakeHost extends ProcessHost {
  final _lines = StreamController<HostLine>.broadcast();
  final _exits = StreamController<int>.broadcast();
  List<String> args = [];

  @override
  Stream<HostLine> get lines => _lines.stream;

  @override
  Stream<int> get exits => _exits.stream;

  @override
  Future<void> spawn(
    String binary,
    List<String> args,
    Map<String, String> env,
  ) async {
    this.args = args;
  }

  @override
  void kill() {}

  void emit(String line) => _lines.add(HostLine(line, false));

  void exitWith(int code) => _exits.add(code);
}

class _ImmediatePersistManager extends SessionManager {
  _ImmediatePersistManager({required String home, required FakeHost host})
    : super(
        home: home,
        resolveAgentBinary: () => 'fake/tether-agent',
        resolveCliBinary: () => 'fake/tether-control',
        hostFactory: () => host,
        elevatedHostFactory: (_) => FakeHost(),
      );

  @override
  Future<void> persist() async {}
}

/// 页面内自带滚动区域，较矮窗口下点之前先滚进视口。
Future<void> _tap(WidgetTester tester, String key) async {
  final finder = find.byKey(Key(key));
  await tester.ensureVisible(finder);
  await tester.pump();
  await tester.tap(finder);
  await tester.pump();
}

void main() {
  late FakeHost host;
  late SessionManager manager;
  late Directory home;

  setUp(() {
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(
          SystemChannels.platform,
          (call) async => null,
        );
    home = Directory.systemTemp.createTempSync('tether-widget-test');
    host = FakeHost();
    manager = SessionManager(
      home: home.path,
      resolveAgentBinary: () => 'fake/tether-agent',
      resolveCliBinary: () => 'fake/tether-control',
      hostFactory: () => host,
      elevatedHostFactory: (_) => FakeHost(),
    );
  });

  testWidgets('create -> manage -> start -> pair code -> filter -> stop', (
    tester,
  ) async {
    // 必须在 binding 的 postTest 之前释放（AgentController 起了 1 秒周期 timer），
    // 所以用 body 内注册的 addTearDown（LIFO，早于全局 tearDown）。
    addTearDown(() {
      manager.dispose();
      try {
        home.deleteSync(recursive: true);
      } on FileSystemException {
        // 在途 persist() 还占着临时目录；测试已经跑完，忽略即可。
      }
    });

    await tester.binding.setSurfaceSize(const Size(1180, 720));
    await tester.pumpWidget(TetherApp(sessions: manager));
    await tester.pump();

    // 零会话自动显示选中的草稿与创建页，不再显示旧空态。
    expect(find.byKey(const Key('empty-title')), findsNothing);
    expect(find.byKey(const Key('session-tab-draft-1')), findsOneWidget);
    expect(find.byKey(const Key('role-agent')), findsOneWidget);
    expect(find.byKey(const Key('new-session-button')), findsOneWidget);
    expect(find.byKey(const Key('quota-hint')), findsOneWidget);

    await _tap(tester, 'role-agent');
    expect(find.byKey(const Key('role-choice')), findsNothing);
    expect(find.byKey(const Key('relay-input')), findsOneWidget);
    expect(find.byKey(const Key('start-button')), findsOneWidget);

    await tester.enterText(
      find.byKey(const Key('relay-input')),
      'ws://127.0.0.1:8091',
    );
    await tester.pump();
    await _tap(tester, 'start-button');

    // 创建只建条目：不 spawn、不 connect，并跳回会话管理页选中新会话。
    expect(manager.sessions.length, 1);
    expect(host.args, isEmpty);
    final id = manager.sessions.first.id;
    expect(find.byKey(Key('session-tab-$id')), findsOneWidget);
    expect(find.byKey(const Key('detail-name')), findsOneWidget);
    expect(find.byKey(const Key('relay-input')), findsNothing);

    // 详情头唯一主操作：未存活时是「启动」。
    await _tap(tester, 'detail-start');
    await tester.pump();
    expect(manager.sessions.first.status, SessionStatus.starting);
    expect(host.args, containsAllInOrder(['-relay', 'ws://127.0.0.1:8091']));

    host.emit('  PAIR CODE:  ABCD-1234');
    await tester.pump();
    expect(find.byKey(const Key('pair-code')), findsOneWidget);
    expect(find.text('ABCD-1234'), findsOneWidget);

    await _tap(tester, 'copy-pair');
    expect(find.text('已复制'), findsOneWidget);

    host.emit(
      '2026-12-05T10:00:00Z RECV id=abc client=cli shell=bash cwd=/tmp timeout=30s',
    );
    host.emit('  cmd: echo ui-flow');
    await tester.pump();
    expect(find.byKey(const Key('confirm-bar')), findsNothing);

    host.emit(
      '2026-12-05T10:00:01Z EXEC screen id=abc level=1 bytes=99 sha=x 100x100 monitor=0 dur=2ms',
    );
    await tester.pump();
    await _tap(tester, 'chip-cmd');
    expect(manager.sessions.first.agent!.filter, 'cmd');
    expect(find.textContaining('capture level=1'), findsNothing);

    await _tap(tester, 'stop-button');
    expect(manager.sessions.first.status, SessionStatus.stopping);

    host.exitWith(0);
    await tester.pump();
    expect(manager.sessions.first.status, SessionStatus.stopped);
    expect(find.byKey(const Key('config-button')), findsNothing);

    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets(
    'an unconfigured draft can add another without losing its own form',
    (tester) async {
      addTearDown(() {
        manager.dispose();
        try {
          home.deleteSync(recursive: true);
        } on FileSystemException {
          // 在途 persist() 还占着临时目录；测试已经跑完，忽略即可。
        }
      });

      await tester.binding.setSurfaceSize(const Size(1180, 800));
      await tester.pumpWidget(TetherApp(sessions: manager));
      await tester.pump();
      expect(find.byKey(const Key('role-choice')), findsOneWidget);

      await _tap(tester, 'new-session-button');
      expect(find.byKey(const Key('session-tab-draft-1')), findsOneWidget);
      expect(find.byKey(const Key('session-tab-draft-2')), findsOneWidget);
      expect(find.byKey(const Key('role-choice')), findsOneWidget);

      await _tap(tester, 'session-tab-draft-1');
      await _tap(tester, 'role-agent');
      await tester.enterText(
        find.byKey(const Key('relay-input')),
        'ws://127.0.0.1:8091',
      );
      await tester.pump();
      await _tap(tester, 'session-tab-draft-2');
      expect(find.byKey(const Key('role-choice')), findsOneWidget);

      await _tap(tester, 'session-tab-draft-1');
      expect(find.byKey(const Key('relay-input')), findsOneWidget);
      expect(find.text('ws://127.0.0.1:8091'), findsOneWidget);
      expect(find.byKey(const Key('session-tab-draft-2')), findsOneWidget);

      await tester.pumpWidget(const SizedBox());
      await tester.pump();
    },
  );

  testWidgets(
    'closing the last session opens a draft; closing that draft exits',
    (tester) async {
      addTearDown(() {
        manager.dispose();
        try {
          home.deleteSync(recursive: true);
        } on FileSystemException {
          // 在途 persist() 还占着临时目录；测试已经跑完，忽略即可。
        }
      });

      manager.dispose();
      manager = _ImmediatePersistManager(home: home.path, host: host);
      final entry = manager.createAgent(
        name: 'box',
        relay: 'ws://127.0.0.1:8091',
      );
      var closeRequests = 0;
      await tester.binding.setSurfaceSize(const Size(1180, 800));
      await tester.pumpWidget(
        TetherApp(sessions: manager, onClose: () => closeRequests++),
      );
      await tester.pump();
      expect(find.byKey(Key('session-tab-${entry.id}')), findsOneWidget);
      expect(find.byKey(const Key('session-tab-draft-1')), findsNothing);

      await _tap(tester, 'detail-remove');
      await tester.pumpAndSettle();
      expect(closeRequests, 0);
      expect(manager.sessions, isEmpty);
      expect(find.byKey(const Key('session-tab-draft-1')), findsOneWidget);
      expect(find.byKey(const Key('role-choice')), findsOneWidget);

      await _tap(tester, 'draft-discard-draft-1');
      expect(closeRequests, 1);
      expect(find.byKey(const Key('session-tab-draft-1')), findsNothing);
      expect(find.byKey(const Key('session-tab-draft-2')), findsNothing);
      expect(find.byKey(const Key('new-session-button')), findsOneWidget);

      await tester.pumpWidget(const SizedBox());
      await tester.pump();
    },
  );
}
