import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:tether_desktop_gui/agent/models.dart';
import 'package:tether_desktop_gui/state/controller_controller.dart';
import 'package:tether_desktop_gui/theme.dart';
import 'package:tether_desktop_gui/ui/controller_run_view.dart';

void main() {
  testWidgets('rail copies the session name and the tether skill', (tester) async {
    await tester.binding.setSurfaceSize(const Size(1100, 1400));
    final calls = <MethodCall>[];
    tester.binding.defaultBinaryMessenger
        .setMockMethodCallHandler(SystemChannels.platform, (call) async {
      calls.add(call);
      return null;
    });
    addTearDown(() => tester.binding.defaultBinaryMessenger
        .setMockMethodCallHandler(SystemChannels.platform, null));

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

    await tester.pumpWidget(MaterialApp(
      theme: buildTheme(),
      home: Scaffold(body: ControllerRunView(controller: c)),
    ));
    await tester.pump();

    expect(find.byKey(const Key('copy-session-name')), findsOneWidget);

    await tester.tap(find.byKey(const Key('copy-session-name')));
    await tester.pump();
    // setData 之后框架可能追加 hasStrings 状态查询，按最后一次 setData 断言。
    String lastCopied() => calls.lastWhere((c) => c.method == 'Clipboard.setData').arguments['text'] as String;
    expect(lastCopied(), 'box');

    await tester.tap(find.byKey(const Key('copy-skill')));
    // skill 文本要读打包资源（真实异步 IO），fake async 下不会完成；
    // 先让真实事件循环跑一轮，再 pump 收尾。
    await tester.runAsync(() => Future<void>.delayed(const Duration(milliseconds: 200)));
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

  testWidgets('long session name keeps the copy button on the rail', (tester) async {
    await tester.binding.setSurfaceSize(const Size(1100, 720));
    final c = ControllerController();
    addTearDown(c.dispose);
    c.state.status = SessionStatus.paired;
    c.state.sessionName = 'rog-z590i-admin-2-with-a-very-long-alias';
    c.state.sid = '9f3a2b';
    c.notifyListeners();

    await tester.pumpWidget(MaterialApp(
      theme: buildTheme(),
      home: Scaffold(body: ControllerRunView(controller: c)),
    ));
    await tester.pump();

    expect(find.byKey(const Key('session-name')), findsOneWidget);
    expect(find.byKey(const Key('copy-session-name')), findsOneWidget);
  });
}
