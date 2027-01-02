# Design (UI/UX)

> Visual and interaction guidelines for the project's UI: design system, tone, layout principles, accessibility. It covers how the interface looks and behaves — not how the frontend code is structured (`code_style.md`). It applies only to projects with a user interface (see `guidelines/workflow.md`).

## Design system / visual language

The interface is built with Tailwind CSS 4 and the `@tailwindcss/forms` plugin; styles are composed with utility classes inside Svelte components, with global base styles in `client/src/app.css`.

- **Theme**: dark. Page background `gray-950` with light text (`gray-100` / `white`).
- **Surfaces**: cards use `gray-900` or `gray-800` with `rounded-lg`, `border border-gray-700` and a subtle shadow on floating panels.
- **Accent**: purple. Primary buttons `bg-purple-600` with hover `bg-purple-700`; active tab underlines and highlights `purple-500` / `purple-400`; progress bars `bg-purple-600`.
- **Destructive / session actions**: red tones, for example the logout button (`border-red-900`, hover `bg-red-800`).
- **Typography**: Tailwind default sans-serif stack; scale from `text-sm` for metadata to `text-4xl font-bold` for the app title.
- **Layout**: centered column with `max-w-4xl` for main views and `max-w-md` for the login card; responsive card rows (`flex-col sm:flex-row`).
- **Components**: login/register card, top header with title and session button, tab navigation, search bar, track cards (cover, title, artist, album, duration, actions), library list, notifications list, settings panel, persistent fixed audio player at the bottom, which reserves bottom padding in the layout.

## Interaction principles

- One page with three views reached through tabs: search, library, settings. View changes happen client-side without reloading.
- Every asynchronous action gives feedback through the notification list: starting, progress, success and error states.
- Downloads are started from a track card and polled until they finish or fail. Tracks already in the library report that they exist.
- Track cards offer a sample preview before download.
- The audio player stays mounted across views so playback continues while browsing.
- Interface copy is written in Spanish. This is the only exception to the project's English language rule (see `guidelines/code_style.md`).

## Accessibility requirements

N/A — no accessibility standard is committed yet. Current components use semantic buttons, labels on form fields and visible focus rings on interactive controls; keep those properties when changing the UI.

## Reference material

None — the components under `client/src/lib/components` are the visual reference. There is no external design system, Figma file or style guide.
