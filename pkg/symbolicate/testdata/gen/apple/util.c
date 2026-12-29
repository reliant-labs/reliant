#include <stdlib.h>
#include <stdio.h>

static inline __attribute__((always_inline)) int checked_div(int a, int b) {
    if (b == 0) abort();
    return a / b;
}

__attribute__((noinline)) int average(const int *xs, int n) {
    int sum = 0;
    for (int i = 0; i < n; i++) sum += xs[i];
    return checked_div(sum, n);
}

int main(int argc, char **argv) {
    int xs[3] = {1, 2, 3};
    printf("%d\n", average(xs, argc - 1));
    return 0;
}
