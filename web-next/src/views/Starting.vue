<!-- Shown only when the server is slow to answer, so a normal start doesn't flash. -->
<template>
  <main
    class="flex min-h-(--screen) animate-[fade-in_200ms_1s_both] items-center justify-center gap-2.5 p-6 text-muted"
  >
    <UIcon name="i-lucide-loader-circle" class="size-5 animate-spin motion-reduce:animate-none" />
    <p role="status">Connecting to the server</p>
  </main>
</template>
