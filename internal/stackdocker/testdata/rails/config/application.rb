require_relative 'boot'
require 'rails'
require 'action_controller/railtie'

Bundler.require(*Rails.groups)

module Fixture
  class Application < Rails::Application
    config.load_defaults 7.2
    config.eager_load = true
    config.secret_key_base = ENV.fetch('SECRET_KEY_BASE', 'fixture-not-secret')
    config.hosts.clear
    config.logger = ActiveSupport::Logger.new($stdout)
  end
end
