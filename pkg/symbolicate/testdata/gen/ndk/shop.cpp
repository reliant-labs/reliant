// libshop.so: a JNI library that aborts in a function the compiler inlines
// (Cart::total into checkout) and traps in another (Ledger::post into
// Java_com_example_shop_Ledger_post). See ../README.md.
#include <jni.h>
#include <stdlib.h>

namespace shop {

struct Cart {
  int items[4];
  int count;

  // Inlined into checkout: the abort's frame is checkout's, with total
  // inlined into it.
  static inline int total(const Cart* cart, int discount) {
    int sum = 0;
    for (int i = 0; i < cart->count; i++) sum += cart->items[i];
    if (discount > sum) abort();
    return sum - discount;
  }
};

__attribute__((noinline)) int checkout(const Cart* cart, int discount) {
  return Cart::total(cart, discount) * 3 + 1;
}

struct Store {
  __attribute__((noinline)) static int buy(int discount) {
    Cart cart = {{1, 2, 3, 4}, 4};
    return checkout(&cart, discount) + 7;
  }
};

struct Ledger {
  static inline int post(int amount) {
    if (amount < 0) __builtin_trap();
    return amount * 2;
  }
};

}  // namespace shop

extern "C" JNIEXPORT jint JNICALL Java_com_example_shop_Cart_checkout(JNIEnv*, jobject, jint discount) {
  return shop::Store::buy(discount) + 11;
}

extern "C" JNIEXPORT jint JNICALL Java_com_example_shop_Ledger_post(JNIEnv*, jobject, jint amount) {
  return shop::Ledger::post(amount) + 5;
}
