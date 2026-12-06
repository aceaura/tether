import 'package:flutter_test/flutter_test.dart';
import 'package:tether_desktop_gui/agent/input_detail.dart';

void main() {
  test('overlapping key spans collapse into one combo', () {
    expect(renderInputDetail('key ctrl down; key c down; key c up; key ctrl up'), '按键 ctrl+c');
  });

  test('sequential keys stay separate', () {
    expect(renderInputDetail('key a down; key a up; key b down; key b up'), '按键 a；按键 b');
  });

  test('a key without an up event is reported as held', () {
    expect(renderInputDetail('key shift down'), '按住 shift');
  });

  test('a click carries the coordinates of the last move', () {
    expect(
      renderInputDetail('move 640,400; mouse left down; mouse left up'),
      '鼠标移动到 (640,400)；鼠标左键点击（640,400）',
    );
  });

  test('a click without a preceding move points at the current cursor', () {
    expect(renderInputDetail('mouse right down; mouse right up'), '鼠标右键点击（当前光标处）');
  });

  test('unpaired button events read as press and release', () {
    expect(renderInputDetail('mouse middle down'), '鼠标中键按下（当前光标处）');
    expect(renderInputDetail('mouse left up'), '鼠标左键抬起（当前光标处）');
  });

  test('wheel keeps vertical and horizontal deltas', () {
    expect(renderInputDetail('wheel -3,0'), '滚轮 垂直-3');
    expect(renderInputDetail('wheel -3,2'), '滚轮 垂直-3 水平2');
  });

  test('text preview shows the first line plus the omitted character count', () {
    expect(renderInputDetail('text "hello" +12 字符'), '输入文本「hello」 +12 字符');
    expect(renderInputDetail('text "hi"'), '输入文本「hi」');
  });

  test('an older agent writing runes still reads as a character count', () {
    expect(renderInputDetail('text "hello" +12 runes'), '输入文本「hello」 +12 字符');
  });

  test('a semicolon inside a text preview does not split the event list', () {
    expect(renderInputDetail('key a down; text "a; b"; key a up'), '按键 a；输入文本「a; b」');
  });

  test('text preview unescapes Go quoting', () {
    expect(renderInputDetail(r'text "say \"hi\""'), '输入文本「say "hi"」');
  });

  test('legacy redacted text still reads as a rune count', () {
    expect(renderInputDetail('text <8 runes>'), '输入文本（8 字符，原文未记录）');
  });

  test('unknown parts pass through unchanged', () {
    expect(renderInputDetail('something-else'), 'something-else');
  });
}
