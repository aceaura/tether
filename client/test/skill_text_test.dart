import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:tether_desktop_gui/agent/models.dart';
import 'package:tether_desktop_gui/services/skill_text.dart';

void main() {
  const home = r'C:\desktop-home';

  ControllerState state() => ControllerState()
    ..sessionName = 'test'
    ..sid = 'eccbe12b6f9d8ddb20c2aec1a'
    ..host = 'GDH260920664'
    ..os = 'windows'
    ..arch = 'amd64'
    ..mode = 'gui'
    ..shell = 'powershell';

  test('bundled manual matches the repo SKILL.md', () {
    final asset = File(skillAssetPath).readAsStringSync();
    final source = File('../skills/tether/SKILL.md').readAsStringSync();
    expect(asset, source);
  });

  test('copied text is a skill named tether that keeps the manual body', () {
    final manual = File(skillAssetPath).readAsStringSync();
    final text = buildSkillText(
      state(),
      manual,
      home: home,
      now: DateTime(2026, 12, 5, 19, 48),
    );
    expect(text.startsWith('---\nname: tether\n'), isTrue);
    expect(text, contains('skills/tether/SKILL.md'));
    expect(text, contains('2026-12-05 19:48'));
    expect(text, contains('| TETHER_HOME | `C:\\desktop-home` |'));
    expect(text, contains('不得换 home、另起 daemon 或重新 connect'));
    expect(text, contains('| target | `test` |'));
    expect(text, contains('| sid | `eccbe12b6f9d8ddb20c2aec1a` |'));
    expect(text, contains('GDH260920664 · windows/amd64'));
    expect(text, isNot(contains('| 策略 |')));
    expect(text, contains('| 模式 | `gui` |'));
    expect(text, contains('| shell | `powershell` |'));
    expect(text, contains('不得自己挑'));
    expect(text, contains('# tether 使用规则手册'));
    expect(text, contains('## 22.'));
  });

  test('manual without frontmatter still yields a tether skill', () {
    final text = buildSkillText(state(), '# 只有正文\n', home: home);
    expect(text.startsWith('---\nname: tether\n'), isTrue);
    expect(text, contains('# 只有正文'));
  });

  test('unpaired session falls back to placeholders', () {
    final text = buildSkillText(
      ControllerState(),
      '---\nname: tether\n---\n正文\n',
      home: home,
    );
    expect(text, contains('| target | `（未建立会话）` |'));
    expect(text, contains('| sid | `—` |'));
  });
}
