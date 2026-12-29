import { registerRootComponent } from 'expo';
import { createElement } from 'react';

import { App } from '@/app/app';
import { createDependencies } from '@/app/composition/create-dependencies';

const dependencies = createDependencies();

registerRootComponent(() => createElement(App, { dependencies }));
