import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:tether_desktop_gui/agent/models.dart';
import 'package:tether_desktop_gui/state/agent_controller.dart';
import 'package:tether_desktop_gui/state/controller_controller.dart';
import 'package:tether_desktop_gui/theme.dart';
import 'package:tether_desktop_gui/ui/controller_rail.dart';
import 'package:tether_desktop_gui/ui/controller_run_view.dart';
import 'package:tether_desktop_gui/ui/rail.dart' as agent_ui;

void main() {
  testWidgets('rail copies the session name and the tether skill', (
    tester,
  ) async {
    await tester.binding.setSurfaceSize(const Size(1100, 1400));
    final calls = <MethodCall>[];
    tester.binding.defaultBinaryMessenger.setMockMethodCallHandler(
      SystemChannels.platform,
      (call) async {
        calls.add(call);
        return null;
      },
    );
    addTearDown(
      () => tester.binding.defaultBinaryMessenger.setMockMethodCallHandler(
        SystemChannels.platform,
        null,
      ),
    );

    final c = ControllerController();
    addTearDown(c.dispose);
    c.state.status = SessionStatus.paired;
    c.state.sessionName = 'box';
    c.state.sid = '9f3a2b';
    c.state.host = 'workstation';
    c.state.os = 'windows';
    c.state.arch = 'amd64';
    c.state.mode = 'gui';
    c.state.shell = 'powershell';
    c.state.ttlLeftSec = 3600;
    c.notifyListeners();

    await tester.pumpWidget(
      MaterialApp(
        theme: buildTheme(),
        home: Scaffold(body: ControllerRunView(controller: c)),
      ),
    );
    await tester.pump();

    expect(find.byKey(const Key('copy-session-name')), findsOneWidget);

    await tester.tap(find.byKey(const Key('copy-session-name')));
    await tester.pump();
    // setData 之后框架可能追加 hasStrings 状态查询，按最后一次 setData 断言。
    String lastCopied() =>
        calls
                .lastWhere((c) => c.method == 'Clipboard.setData')
                .arguments['text']
            as String;
    expect(lastCopied(), 'box');

    await tester.tap(find.byKey(const Key('copy-skill')));
    // skill 文本要读打包资源（真实异步 IO），fake async 下不会完成；
    // 先让真实事件循环跑一轮，再 pump 收尾。
    await tester.runAsync(
      () => Future<void>.delayed(const Duration(milliseconds: 200)),
    );
    await tester.pumpAndSettle();
    final skill = lastCopied();
    expect(skill.startsWith('---\nname: tether\n'), isTrue);
    expect(skill, contains('skills/tether/SKILL.md'));
    expect(skill, contains('| target | `box` |'));

    expect(find.byKey(const Key('copy-context')), findsOneWidget);
    await tester.tap(find.byKey(const Key('copy-context')));
    await tester.pumpAndSettle();
    final context = lastCopied();
    expect(context, contains('tether-control ls --json'));
    expect(context, contains('`--target box`'));
  });

  testWidgets('paired rail fits without scrolling at the desktop baseline', (
    tester,
  ) async {
    // 1180×800 窗口扣除 34px 标题栏、40px 标签条、26px 状态条。
    await tester.binding.setSurfaceSize(const Size(1180, 700));
    final c = ControllerController();
    addTearDown(c.dispose);
    c.state.status = SessionStatus.paired;
    c.state.sessionName = 'rog-z590i';
    c.state.relay = 'tether1:ap-east-1:x6gt57fq2e';
    c.state.remoteState = 'ONLINE';
    c.state.sid = '660449eaf4dfcff70f5bf6120e6d0b02';
    c.state.host = 'ROG-Z590i';
    c.state.os = 'windows';
    c.state.arch = 'amd64';
    c.state.mode = 'gui';
    c.state.shell = 'powershell';
    c.notifyListeners();

    await tester.pumpWidget(
      MaterialApp(
        theme: buildTheme(),
        home: Scaffold(body: ControllerRunView(controller: c)),
      ),
    );
    await tester.pump();

    final scrollable = find.descendant(
      of: find.byType(ControllerRail),
      matching: find.byType(Scrollable),
    );
    expect(scrollable, findsOneWidget);
    expect(
      tester.state<ScrollableState>(scrollable).position.maxScrollExtent,
      0,
    );
    expect(find.byKey(const Key('copy-context')), findsOneWidget);
    expect(find.text('完整操作说明，复制给助手即可使用。'), findsOneWidget);
    expect(find.text('含目标与 CLI 入口，不含 relay 密钥。'), findsNothing);
    expect(find.byKey(const Key('disconnect-button')), findsOneWidget);
    expect(find.byKey(const Key('restart-button')), findsNothing);
  });

  testWidgets('first start and later reconnect use distinct labels', (
    tester,
  ) async {
    await tester.binding.setSurfaceSize(const Size(1100, 700));
    final c = ControllerController();
    final a = AgentController();
    addTearDown(c.dispose);
    addTearDown(a.dispose);

    await tester.pumpWidget(
      MaterialApp(
        theme: buildTheme(),
        home: Scaffold(body: ControllerRunView(controller: c)),
      ),
    );
    await tester.pump();

    expect(find.byKey(const Key('rail-start')), findsOneWidget);
    expect(find.text('建立连接'), findsOneWidget);
    expect(find.text('重新连接'), findsNothing);
    expect(find.byKey(const Key('disconnect-button')), findsNothing);
    expect(find.byKey(const Key('controller-config-button')), findsNothing);
    expect(find.text('返回配置'), findsNothing);

    c.state.status = SessionStatus.stopped;
    c.notifyListeners();
    await tester.pump();
    expect(find.text('建立连接'), findsNothing);
    expect(find.text('重新连接'), findsOneWidget);

    c.state.status = SessionStatus.error;
    c.notifyListeners();
    await tester.pump();
    expect(find.byKey(const Key('rail-repair')), findsOneWidget);
    expect(find.text('重新连接'), findsOneWidget);
    expect(find.byKey(const Key('disconnect-button')), findsNothing);
    expect(find.text('重试连接'), findsNothing);

    await tester.pumpWidget(
      MaterialApp(
        theme: buildTheme(),
        home: Scaffold(body: agent_ui.Rail(controller: a)),
      ),
    );
    await tester.pump();
    expect(find.byKey(const Key('rail-start')), findsOneWidget);
    expect(find.text('建立连接'), findsOneWidget);
    expect(find.text('重新连接'), findsNothing);
    expect(find.byKey(const Key('stop-button')), findsNothing);

    a.state.status = SessionStatus.stopped;
    a.notifyListeners();
    await tester.pumpWidget(
      MaterialApp(
        theme: buildTheme(),
        home: Scaffold(body: agent_ui.Rail(controller: a)),
      ),
    );
    await tester.pump();
    expect(find.text('建立连接'), findsNothing);
    expect(find.text('重新连接'), findsOneWidget);

    a.state.status = SessionStatus.error;
    await tester.pumpWidget(
      MaterialApp(
        theme: buildTheme(),
        home: Scaffold(body: agent_ui.Rail(controller: a)),
      ),
    );
    await tester.pump();
    expect(find.byKey(const Key('rail-repair')), findsOneWidget);
    expect(find.text('重新连接'), findsOneWidget);
    expect(find.byKey(const Key('stop-button')), findsNothing);
    expect(find.text('重试连接'), findsNothing);
  });

  testWidgets('long session name keeps the copy button on the rail', (
    tester,
  ) async {
    await tester.binding.setSurfaceSize(const Size(1100, 720));
    final c = ControllerController();
    addTearDown(c.dispose);
    c.state.status = SessionStatus.paired;
    c.state.sessionName = 'rog-z590i-admin-2-with-a-very-long-alias';
    c.state.sid = '9f3a2b';
    c.notifyListeners();

    await tester.pumpWidget(
      MaterialApp(
        theme: buildTheme(),
        home: Scaffold(body: ControllerRunView(controller: c)),
      ),
    );
    await tester.pump();

    expect(find.byKey(const Key('session-name')), findsOneWidget);
    expect(find.byKey(const Key('copy-session-name')), findsOneWidget);
  });
}
