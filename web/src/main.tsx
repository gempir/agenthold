import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { QueryClientProvider } from '@tanstack/react-query';
import { RouterProvider } from '@tanstack/react-router';
import { createAppRouter } from './router';
import { restoreTheme } from './lib/theme';
import { driveAmbientCss } from './lib/ambientCss';
import { installStarfield } from './lib/starfield';
import { installViewportLock } from './lib/viewport';
import '@xterm/xterm/css/xterm.css';
import './index.css';

restoreTheme();
installViewportLock();
installStarfield();
driveAmbientCss();
const { router, queryClient } = createAppRouter();

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  </StrictMode>,
);
