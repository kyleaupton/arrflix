<script setup lang="ts">
// Stands in for a title page: the brightest artwork there could be, and enough
// below it to scroll.
const episodes = Array.from({ length: 30 }, (_, i) => `Episode ${i + 1}`)
</script>

<template>
  <div>
    <div
      class="-mr-(--page-right) -ml-(--page-left) flex h-100 flex-col justify-end bg-linear-to-br from-white via-sky-100 to-amber-100"
    >
      <div
        class="bg-linear-to-b from-transparent to-(--ui-bg) pt-24 pr-(--page-right) pb-4 pl-(--page-left)"
      >
        <h1 class="type-title px-5 @2xl:px-10">Artwork behind the frame</h1>
      </div>
    </div>
    <ul class="px-5 py-6 @2xl:px-10">
      <li v-for="episode in episodes" :key="episode" class="border-b border-default py-5">
        <RouterLink to="/library">{{ episode }}</RouterLink>
      </li>
    </ul>
  </div>
</template>
