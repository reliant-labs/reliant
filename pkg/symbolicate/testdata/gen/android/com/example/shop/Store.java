package com.example.shop;

public class Store {
    public int buy(int n) {
        Cart cart = new Cart();
        for (int i = 0; i < 3; i++) {
            cart.add(n);
        }
        return cart.checkout(n * 100);
    }

    public static void main(String[] args) {
        try {
            System.out.println(new Store().buy(args.length + 1));
        } catch (IllegalStateException e) {
            throw new RuntimeException("purchase failed", e);
        }
    }
}
