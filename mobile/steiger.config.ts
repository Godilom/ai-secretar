import fsd from '@feature-sliced/steiger-plugin';
import { defineConfig } from 'steiger';

// Официальный набор правил FSD целиком, без отключений
export default defineConfig([...fsd.configs.recommended]);
