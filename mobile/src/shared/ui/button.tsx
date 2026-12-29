import {
  ActivityIndicator,
  Pressable,
  StyleSheet,
  type StyleProp,
  type ViewStyle,
} from 'react-native';

import { Icon, type IconName } from './icon';
import { Text } from './text';
import { radius, useTheme, type Theme } from './theme';

type ButtonVariant = 'filled' | 'tonal' | 'outlined' | 'text';

interface ButtonProps {
  label: string;
  onPress: () => void;
  variant?: ButtonVariant;
  icon?: IconName;
  disabled?: boolean;
  loading?: boolean;
  style?: StyleProp<ViewStyle>;
}

const colors: Record<ButtonVariant, { background: keyof Theme | null; text: keyof Theme }> = {
  filled: { background: 'primary', text: 'onPrimary' },
  tonal: { background: 'primarySoft', text: 'onPrimarySoft' },
  outlined: { background: null, text: 'primary' },
  text: { background: null, text: 'primary' },
};

export function Button({
  label,
  onPress,
  variant = 'filled',
  icon,
  disabled = false,
  loading = false,
  style,
}: ButtonProps) {
  const theme = useTheme();
  const { background, text } = colors[variant];
  const isDisabled = disabled || loading;

  return (
    <Pressable
      accessibilityRole="button"
      accessibilityLabel={label}
      accessibilityState={{ disabled: isDisabled, busy: loading }}
      disabled={isDisabled}
      onPress={onPress}
      style={({ pressed }) => [
        styles.button,
        background && { backgroundColor: theme[background] },
        variant === 'outlined' && { borderWidth: 1, borderColor: theme.border },
        (pressed || isDisabled) && styles.faded,
        style,
      ]}
    >
      {loading ? (
        <ActivityIndicator size="small" color={theme[text]} />
      ) : (
        <>
          {icon && <Icon name={icon} size={18} color={text} />}
          <Text color={text} weight="600" numberOfLines={2} style={styles.label}>
            {label}
          </Text>
        </>
      )}
    </Pressable>
  );
}

const styles = StyleSheet.create({
  button: {
    minHeight: 48,
    paddingHorizontal: 14,
    borderRadius: radius.medium,
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'center',
    gap: 8,
  },
  label: { flexShrink: 1, textAlign: 'center' },
  faded: { opacity: 0.5 },
});
