import MaterialIcons from '@expo/vector-icons/MaterialIcons';
import type { ComponentProps } from 'react';

import { useTheme, type Theme } from './theme';

export type IconName = ComponentProps<typeof MaterialIcons>['name'];

interface IconProps {
  name: IconName;
  size?: number;
  color?: keyof Theme;
}

/** Украшение рядом с текстом: экранный диктор его пропускает */
export function Icon({ name, size = 20, color = 'textMuted' }: IconProps) {
  const theme = useTheme();
  return (
    <MaterialIcons
      name={name}
      size={size}
      color={theme[color]}
      accessibilityElementsHidden
      importantForAccessibility="no"
      aria-hidden
    />
  );
}
