import { StyleSheet, Text as NativeText, type TextProps as NativeTextProps } from 'react-native';

import { useTheme, type Theme } from './theme';

type Variant = 'headline' | 'title' | 'subtitle' | 'body' | 'small';

interface TextProps extends NativeTextProps {
  variant?: Variant;
  color?: keyof Theme;
  weight?: '400' | '500' | '600' | '700' | '800';
}

export function Text({ variant = 'body', color = 'text', weight, style, ...rest }: TextProps) {
  const theme = useTheme();
  return (
    <NativeText
      {...rest}
      style={[styles[variant], { color: theme[color] }, weight && { fontWeight: weight }, style]}
    />
  );
}

const styles = StyleSheet.create({
  headline: { fontSize: 24, lineHeight: 30, fontWeight: '700' },
  title: { fontSize: 22, lineHeight: 28, fontWeight: '700' },
  subtitle: { fontSize: 16, lineHeight: 22, fontWeight: '500' },
  body: { fontSize: 15, lineHeight: 21 },
  small: { fontSize: 13, lineHeight: 18 },
});
