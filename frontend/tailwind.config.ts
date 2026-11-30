/**
 * tailwind.config.ts - Tailwind CSS configuration
 *
 * Note: This config is loaded via @config directive in globals.css
 * Only extend theme here, base colors come from CSS variables in globals.css
 */
import type { Config } from 'tailwindcss'

const config: Config = {
  darkMode: ['class'],
  content: ['./index.html', './src/**/*.{vue,js,ts,jsx,tsx}'],
  theme: {
    extend: {
      borderRadius: {
        lg: 'var(--radius)',
        md: 'calc(var(--radius) - 2px)',
        sm: 'calc(var(--radius) - 4px)',
      },
    },
  },
  plugins: [require('tailwindcss-animate')],
}

export default config
