@password_recovery
Feature: Password recovery

  Scenario: Recover an existing account and revoke previous sessions
    Given an authenticated technical user
    When the visitor completes password recovery using a recovery OTP and a valid different password
    Then password recovery succeeds
    And the previous access token and refresh cookie are rejected
    And only the recovered password can start authentication

  Scenario: Recovery preserves the configured second factor
    Given a verified technical user with email second factor enabled
    When the visitor completes password recovery using a recovery OTP and a valid different password
    And the user submits the recovered password
    Then an email login challenge is issued without access or refresh credentials
    When the user submits the correct login OTP for that challenge
    Then authentication succeeds

  Scenario: Recovery request does not disclose existence of an account
    Given a verified technical user and an unused email address
    When the visitor requests password recovery for each address
    Then both responses have the same generic accepted response shape
    And no session is issued

  Scenario: A consumed recovery code cannot reset the password again
    Given a technical user who completed password recovery
    When the visitor repeats the recovery completion with a different password
    Then password recovery is rejected
    And only the recovered password can start authentication
